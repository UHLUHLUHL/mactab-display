package main

import (
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"
)

const clipboardTextLimit = 4 * 1024 * 1024
const clipboardImageLimit = 32 * 1024 * 1024

type localClipboard struct {
	OriginOffer string   `json:"originOffer,omitempty"`
	Generation  uint64   `json:"generation"`
	Kind        string   `json:"kind"`
	ContentPath string   `json:"contentPath,omitempty"`
	Paths       []string `json:"paths,omitempty"`
}
type readyClipboard struct {
	JobID              string          `json:"jobId,omitempty"`
	Cancel             <-chan struct{} `json:"-"`
	OfferID            string          `json:"offerId"`
	Kind               string          `json:"kind"`
	ContentPath        string          `json:"contentPath,omitempty"`
	Paths              []string        `json:"paths,omitempty"`
	ExpectedGeneration uint64          `json:"expectedGeneration"`
	PasteTarget        uint64          `json:"pasteTarget,omitempty"`
}
type exchangeClipboard interface {
	read() (localClipboard, bool)
	generation() uint64
	apply(readyClipboard) (uint64, error)
	close()
}
type localSelection struct {
	offer   exchangeOffer
	clip    localClipboard
	refs    int
	expired bool
}
type remoteSelection struct {
	offer    exchangeOffer
	observed uint64
	revision uint64 // Cancellation revision at activation, not the remote offer revision.
}
type exchangePasteRequest struct{ target, revision, expected uint64 }
type exchangeEngine struct {
	sendingActive, receivingActive  atomic.Bool
	cancelRevision                  atomic.Uint64
	control, bulk                   *exchangeConn
	session, localID, peerID, cache string
	clipboard                       exchangeClipboard
	done                            chan struct{}
	once                            sync.Once
	mu                              sync.Mutex
	enabled                         bool
	generation, revision            uint64
	current                         string
	selections                      map[string]*localSelection
	remote                          map[string]remoteSelection
	pending                         *remoteSelection
	receiving                       *exchangeReceiveJob
	sending                         *exchangeSendJob
	completed                       map[string]bool
	out                             chan exchangeFrame
	pasteReady                      atomic.Bool
	pendingExpected                 atomic.Uint64
	entryRevision                   atomic.Uint64
	pastes                          chan exchangePasteRequest
	leaves                          chan struct{}
	enters                          chan struct{}
	entryRequested                  atomic.Bool
	active                          atomic.Bool
	waitActivation                  string
	waitGeneration                  uint64
	waitRevision                    uint64
	waitUntil                       time.Time
	waitTarget                      uint64
	pulls                           []string
	remoteCaps                      map[string]bool
	remoteRevision                  uint64
	onEvent                         func(string, string, uint64)
}

func newExchangeEngine(c, b *exchangeConn, session, localID, peerID string, clipboard exchangeClipboard) *exchangeEngine {
	root, _ := os.UserCacheDir()
	return newExchangeEngineAt(c, b, session, localID, peerID, clipboard, filepath.Join(root, "MacTabDesktopExchange"))
}
func newExchangeEngineAt(c, b *exchangeConn, session, localID, peerID string, clipboard exchangeClipboard, cache string) *exchangeEngine {
	e := &exchangeEngine{control: c, bulk: b, session: session, localID: localID, peerID: peerID, cache: cache, clipboard: clipboard,
		done: make(chan struct{}), selections: map[string]*localSelection{}, remote: map[string]remoteSelection{}, completed: map[string]bool{}, out: make(chan exchangeFrame, 32), pastes: make(chan exchangePasteRequest, 1), leaves: make(chan struct{}, 1), enters: make(chan struct{}, 1), remoteCaps: map[string]bool{}}
	e.onEvent = func(kind, id string, n uint64) { log.Printf("Exchange %s job=%s bytes=%d", kind, id, n) }
	return e
}
func (e *exchangeEngine) event(kind, id string, n uint64) {
	if e.onEvent != nil {
		e.onEvent(kind, id, n)
	}
}
func (e *exchangeEngine) close() {
	e.once.Do(func() {
		e.pasteReady.Store(false)
		e.active.Store(false)
		close(e.done)
		e.control.Close()
		e.bulk.Close()
		e.cancelJobs()
		e.clipboard.close()
	})
}
func (e *exchangeEngine) send(m exchangeMessage) {
	m.Version = exchangeVersion
	m.Session = e.session
	m.MessageID = exchangeID()
	select {
	case <-e.done:
		return
	default:
	}
	select {
	case e.out <- exchangeFrame{Message: m}:
	default:
		go e.close()
	}
}
func (e *exchangeEngine) run() {
	defer e.close()
	go func() {
		for {
			select {
			case <-e.done:
				return
			case f := <-e.out:
				if e.control.write(f.Message, f.Payload) != nil {
					e.close()
					return
				}
			}
		}
	}()
	go e.readBulk()
	incoming := make(chan exchangeFrame, 8)
	go func() {
		for {
			f, err := e.control.read()
			if err != nil {
				e.close()
				return
			}
			select {
			case incoming <- f:
			case <-e.done:
				return
			}
		}
	}()
	e.send(exchangeMessage{Type: "exchange.capabilities", Capabilities: []string{"clipboardText", "clipboardImage", "filePaste", "folderTransfer"}})
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-e.done:
			return
		case <-e.enters:
			e.entryRequested.Store(false)
			revision := e.entryRevision.Load()
			if !e.active.Load() || revision != e.cancelRevision.Load() {
				continue
			}
			e.waitActivation = exchangeID()
			e.waitGeneration = e.pendingExpected.Load()
			e.waitRevision = revision
			e.waitUntil = time.Now().Add(5 * time.Second)
			e.mu.Lock()
			e.pending = nil
			e.mu.Unlock()
			e.event("paste_pending", e.waitActivation, 0)
			e.send(exchangeMessage{Type: "clipboard.pull", Activation: e.waitActivation})
		case <-e.leaves:
			if c, changed := e.clipboard.read(); changed {
				e.offerLocal(c)
			}

		case pasteRequest := <-e.pastes:
			e.processPaste(pasteRequest)
		case f := <-incoming:
			if f.Message.Session != e.session || f.Message.Version != exchangeVersion || len(f.Payload) > 0 {
				return
			}
			e.receiveControl(f.Message)
		case <-tick.C:
			e.flushPulls()
			if e.waitActivation != "" && (time.Now().After(e.waitUntil) || e.waitRevision != e.cancelRevision.Load()) {
				e.waitActivation = ""
				e.waitTarget = 0
				e.pasteReady.Store(false)
				e.event("clipboard_unavailable", "", 0)
			}
			e.mu.Lock()
			enabled := e.enabled
			e.mu.Unlock()
			if enabled {
				if clip, changed := e.clipboard.read(); changed {
					e.offerLocal(clip)
				}
			}
		}
	}
}
func (e *exchangeEngine) setEnabled(on bool) {
	e.mu.Lock()
	was := e.enabled
	e.enabled = on
	e.active.Store(on)
	if !on {
		e.pending = nil
		e.pasteReady.Store(false)
	}
	e.mu.Unlock()
	e.send(exchangeMessage{Type: "exchange.settings", Enabled: &on})
	if on && !was {
		if c, ok := e.clipboard.read(); ok {
			e.offerLocal(c)
		}
	}
}
func (e *exchangeEngine) offerLocal(c localClipboard) {
	if c.Generation == 0 {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if !e.enabled || c.Generation == e.generation {
		return
	}
	if c.OriginOffer != "" && (c.OriginOffer == e.current || (e.receiving != nil && e.receiving.offer.ID == c.OriginOffer)) {
		e.generation = c.Generation
		e.current = c.OriginOffer
		return
	}
	e.generation = c.Generation
	e.pending = nil
	e.pasteReady.Store(false)
	e.revision++
	for id, s := range e.selections {
		s.expired = true
		if s.refs == 0 {
			delete(e.selections, id)
		}
	}
	e.current = ""
	e.send(exchangeMessage{Type: "clipboard.revoke"})
	if c.Kind != "text" && c.Kind != "image" && c.Kind != "files" {
		e.send(exchangeMessage{Type: "clipboard.revoke"})
		return
	}
	o := exchangeOffer{ID: exchangeID(), Origin: e.localID, Revision: e.revision, Kind: c.Kind}
	if c.Kind == "files" {
		if len(c.Paths) == 0 || len(c.Paths) > 256 {
			return
		}
		seen := map[string]bool{}
		for _, p := range c.Paths {
			fi, err := os.Lstat(p)
			if err != nil || fi.Mode()&os.ModeSymlink != 0 || (!fi.IsDir() && !fi.Mode().IsRegular()) {
				e.event("unsupported_selection", "", 0)
				return
			}
			name := filepath.Base(p)
			if !validExchangePath(name) || seen[exchangePathKey(name)] {
				e.event("invalid_selection", "", 0)
				return
			}
			seen[exchangePathKey(name)] = true
			o.Roots = append(o.Roots, exchangeRoot{name, fi.IsDir()})
		}
	} else {
		fi, err := os.Stat(c.ContentPath)
		limit := int64(clipboardTextLimit)
		if c.Kind == "image" {
			limit = clipboardImageLimit
		}
		if err != nil || !fi.Mode().IsRegular() || fi.Size() > limit || fi.Size() < 0 {
			return
		}
		o.Bytes = uint64(fi.Size())
	}
	e.current = o.ID
	e.selections[o.ID] = &localSelection{offer: o, clip: c}
	e.send(exchangeMessage{Type: "clipboard.offer", Offer: &o})
}
func validRemoteOffer(o *exchangeOffer, peerID string) bool {
	if o == nil || !validExchangeID(o.ID) || o.Origin != peerID || o.Revision == 0 {
		return false
	}
	switch o.Kind {
	case "text":
		return o.Bytes <= clipboardTextLimit
	case "image":
		return o.Bytes <= clipboardImageLimit
	case "files":
		if len(o.Roots) == 0 || len(o.Roots) > 256 {
			return false
		}
		seen := map[string]bool{}
		for _, r := range o.Roots {
			k := exchangePathKey(r.Name)
			if !validExchangePath(r.Name) || filepath.Base(r.Name) != r.Name || seen[k] {
				return false
			}
			seen[k] = true
		}
		return true
	}
	return false
}
func (e *exchangeEngine) receiveControl(m exchangeMessage) {
	if m.Type == "exchange.capabilities" {
		e.mu.Lock()
		e.remoteCaps = map[string]bool{}
		for _, cap := range m.Capabilities {
			e.remoteCaps[cap] = true
		}
		if local := e.selections[e.current]; local != nil {
			e.send(exchangeMessage{Type: "clipboard.offer", Offer: &local.offer})
		}
		e.mu.Unlock()
		return
	}
	if m.Type == "exchange.settings" && m.Enabled != nil {
		e.mu.Lock()
		e.enabled = *m.Enabled
		e.active.Store(*m.Enabled)
		if !e.enabled {
			e.pending = nil
			e.pasteReady.Store(false)
		}
		e.mu.Unlock()
		return
	}
	e.mu.Lock()
	enabled := e.enabled
	e.mu.Unlock()
	if m.Type == "transfer.cancel" || m.Type == "transfer.failed" {
		e.cancelJob(m.JobID, m.Reason)
		return
	}
	if m.Type == "transfer.complete" || m.Type == "transfer.progress" {
		e.mu.Lock()
		sourceJob := e.sending != nil && e.sending.id == m.JobID
		receiverJob := e.receiving != nil && e.receiving.id == m.JobID
		completed := e.completed[m.JobID]
		e.mu.Unlock()
		if m.Type == "transfer.complete" && (sourceJob || completed) {
			e.event("complete", m.JobID, m.Bytes)
		}
		if m.Type == "transfer.progress" && (sourceJob || receiverJob) {
			e.event("progress", m.JobID, m.Bytes)
		}
		return
	}
	if !enabled {
		return
	}
	switch m.Type {
	case "clipboard.pull":
		if !validExchangeID(m.Activation) {
			return
		}
		if c, changed := e.clipboard.read(); changed {
			e.offerLocal(c)
		}
		e.mu.Lock()
		fresh := e.sourceFresh()
		e.mu.Unlock()
		if !fresh {
			if len(e.pulls) < 8 {
				e.pulls = append(e.pulls, m.Activation)
			}
			return
		}
		e.activateLocal(m.Activation)
	case "clipboard.unavailable", "clipboard.unchanged":
		if m.Activation != e.waitActivation || e.waitActivation == "" || e.waitRevision != e.cancelRevision.Load() {
			return
		}
		target := e.waitTarget
		e.waitActivation = ""
		e.waitTarget = 0
		e.pasteReady.Store(false)
		if m.Type == "clipboard.unchanged" && target != 0 {
			_, _ = e.clipboard.apply(readyClipboard{Kind: "replay", ExpectedGeneration: e.waitGeneration, PasteTarget: target})
		} else if target != 0 {
			e.replayNewerLocal(target, e.waitGeneration)
		} else {
			e.event("clipboard_unavailable", "", 0)
		}
	case "clipboard.offer":
		if !validRemoteOffer(m.Offer, e.peerID) {
			return
		}
		e.mu.Lock()
		required := map[string]string{"text": "clipboardText", "image": "clipboardImage", "files": "filePaste"}[m.Offer.Kind]
		supported := e.remoteCaps[required]
		for _, root := range m.Offer.Roots {
			if root.Directory && !e.remoteCaps["folderTransfer"] {
				supported = false
			}
		}
		if supported && m.Offer.Revision > e.remoteRevision {
			e.remoteRevision = m.Offer.Revision
			e.remote = map[string]remoteSelection{m.Offer.ID: {offer: *m.Offer, observed: e.clipboard.generation()}}
		}
		e.mu.Unlock()
	case "clipboard.revoke":
		e.mu.Lock()
		e.remote = map[string]remoteSelection{}
		e.pending = nil
		e.pasteReady.Store(false)
		e.mu.Unlock()
	case "clipboard.activate":
		if m.Activation == "" || m.Activation != e.waitActivation || e.waitRevision != e.cancelRevision.Load() {
			return
		}
		target := e.waitTarget
		if m.Activation != "" && e.clipboard.generation() != e.waitGeneration {
			e.waitActivation = ""
			e.waitTarget = 0
			e.pasteReady.Store(false)
			if target != 0 {
				e.replayNewerLocal(target, e.waitGeneration)
			}
			return
		}
		e.waitActivation = ""
		e.waitTarget = 0
		e.mu.Lock()
		r, ok := e.remote[m.OfferID]
		localCopyChanged := ok && e.clipboard.generation() != r.observed
		if ok && e.clipboard.generation() == r.observed && e.waitRevision == e.cancelRevision.Load() {
			r.revision = e.waitRevision
			e.pending = &r
			e.pendingExpected.Store(r.observed)
			e.pasteReady.Store(true)
		} else {
			ok = false
		}
		e.mu.Unlock()
		if !ok {
			e.pasteReady.Store(false)
			if target != 0 && localCopyChanged {
				e.replayNewerLocal(target, r.observed)
			} else {
				e.event("clipboard_unavailable", "", 0)
			}
		}
		if ok {
			e.event("paste_pending", r.offer.ID, 0)
			if r.offer.Kind != "files" || target != 0 {
				e.request(r, target)
			}
		}
	case "transfer.request":
		go e.serveSelection(m.OfferID, m.JobID)
	case "transfer.cancel", "transfer.failed":
		e.cancelJob(m.JobID, m.Reason)
	}
}
func (e *exchangeEngine) leaving() {
	if !e.active.Load() {
		return
	}
	select {
	case e.leaves <- struct{}{}:
	default:
	}
}
func (e *exchangeEngine) entering() {
	if !e.active.Load() {
		return
	}
	e.entryRevision.Store(e.cancelRevision.Load())
	e.pendingExpected.Store(e.clipboard.generation())
	e.entryRequested.Store(true)
	e.pasteReady.Store(true)
	select {
	case e.enters <- struct{}{}:
	default:
	}
}
func (e *exchangeEngine) activateLocal(activation string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if !e.enabled {
		return
	}
	if e.current == "" {
		e.send(exchangeMessage{Type: "clipboard.unavailable", Activation: activation})
		return
	}
	if s := e.selections[e.current]; s != nil {
		e.send(exchangeMessage{Type: "clipboard.activate", OfferID: e.current, Activation: activation})
	} else {
		e.send(exchangeMessage{Type: "clipboard.unchanged", OfferID: e.current, Activation: activation})
	}
}
func (e *exchangeEngine) flushPulls() {
	if len(e.pulls) == 0 {
		return
	}
	if c, changed := e.clipboard.read(); changed {
		e.offerLocal(c)
	}
	e.mu.Lock()
	ready := e.sourceFresh()
	e.mu.Unlock()
	if ready {
		pulls := e.pulls
		e.pulls = nil
		for _, id := range pulls {
			e.activateLocal(id)
		}
	}
}
func (e *exchangeEngine) paste(target uint64) bool {
	if !e.pasteReady.Load() {
		return false
	}
	select {
	case e.pastes <- exchangePasteRequest{target: target, revision: e.cancelRevision.Load(), expected: e.pendingExpected.Load()}:
	default:
	}
	return true
}
func (e *exchangeEngine) processPaste(request exchangePasteRequest) {
	if request.revision != e.cancelRevision.Load() {
		return
	}
	if e.entryRequested.Load() || e.waitActivation != "" {
		e.waitTarget = request.target
		return
	}
	if !e.preparePaste(request.target) {
		e.replayNewerLocal(request.target, request.expected)
	}
}

// A deferred shortcut may fall back only when a new native copy superseded
// the remote offer. Revocation or a failed activation cannot paste old data.
func (e *exchangeEngine) replayNewerLocal(target, expected uint64) {
	current := e.clipboard.generation()
	if current == expected {
		e.event("clipboard_unavailable", "", 0)
		return
	}
	_, _ = e.clipboard.apply(readyClipboard{Kind: "replay", ExpectedGeneration: current, PasteTarget: target})
}
func (e *exchangeEngine) preparePaste(target uint64) bool {
	e.mu.Lock()
	r := e.pending
	if !e.enabled || r == nil || e.clipboard.generation() != r.observed {
		e.mu.Unlock()
		return false
	}
	if e.receiving != nil {
		if e.receiving.offer.ID == r.offer.ID && e.receiving.target == 0 {
			e.receiving.target = target
		}
		e.mu.Unlock()
		return true
	}
	copy := *r
	e.mu.Unlock()
	e.request(copy, target)
	return true
}
func (e *exchangeEngine) request(r remoteSelection, target uint64) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if !e.enabled || e.receiving != nil || !e.pasteReady.Load() || e.cancelRevision.Load() != r.revision || e.clipboard.generation() != r.observed {
		return
	}
	if err := os.MkdirAll(e.cache, 0700); err != nil {
		e.event("cache_unavailable", "", 0)
		return
	}
	id := exchangeID()
	stage := filepath.Join(e.cache, "."+id+".partial")
	if os.Mkdir(stage, 0700) != nil {
		return
	}
	j := &exchangeReceiveJob{id: id, offer: r.offer, expected: r.observed, target: target, stage: stage, seen: map[string]bool{}, cancel: make(chan struct{})}
	e.receiving = j
	e.receivingActive.Store(true)
	e.event("preparing", id, 0)
	e.send(exchangeMessage{Type: "transfer.request", OfferID: r.offer.ID, JobID: id})
}
func (e *exchangeEngine) cancelJobs() {
	e.cancelRevision.Add(1)
	e.mu.Lock()
	var ids []string
	if e.sending != nil {
		ids = append(ids, e.sending.id)
	}
	if e.receiving != nil {
		ids = append(ids, e.receiving.id)
	}
	e.pending = nil
	e.pasteReady.Store(false)
	e.mu.Unlock()
	for _, id := range ids {
		e.send(exchangeMessage{Type: "transfer.cancel", JobID: id})
		e.cancelJob(id, "cancelled")
	}
}
func (e *exchangeEngine) cancelJob(id, reason string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.sending != nil && e.sending.id == id {
		e.sending.stop()
		e.event("cancelled", id, 0)
	}
	if j := e.receiving; j != nil && j.id == id {
		j.stop()
		e.receiving = nil
		e.receivingActive.Store(false)
		e.event("cancelled", id, j.bytes)
	}
}
func (e *exchangeEngine) finish(j *exchangeReceiveJob) {
	e.mu.Lock()
	if e.receiving != j {
		e.mu.Unlock()
		return
	}
	e.mu.Unlock()
	j.mu.Lock()
	select {
	case <-j.cancel:
		j.mu.Unlock()
		return
	default:
	}
	if j.file != nil {
		j.mu.Unlock()
		e.failReceive(j, errors.New("unfinished_file"))
		return
	}
	destination := filepath.Join(e.cache, j.id)
	if err := os.Rename(j.stage, destination); err != nil {
		j.mu.Unlock()
		e.failReceive(j, err)
		return
	}
	j.mu.Unlock()
	e.mu.Lock()
	ready := readyClipboard{JobID: j.id, Cancel: j.cancel, OfferID: j.offer.ID, Kind: j.offer.Kind, ExpectedGeneration: j.expected, PasteTarget: j.target}
	if j.offer.Kind == "files" {
		for _, r := range j.offer.Roots {
			ready.Paths = append(ready.Paths, filepath.Join(destination, r.Name))
		}
	} else {
		ready.ContentPath = filepath.Join(destination, "clipboard")
	}
	e.mu.Unlock()
	generation, err := e.clipboard.apply(ready)
	e.mu.Lock()
	if e.receiving != j {
		e.mu.Unlock()
		return
	}
	e.receiving = nil
	e.receivingActive.Store(false)
	if err == nil {
		e.generation = generation
		e.current = j.offer.ID
		if e.pending != nil && e.pending.offer.ID == j.offer.ID {
			e.pending = nil
			e.pasteReady.Store(false)
		}
	}
	e.mu.Unlock()
	if err != nil {
		e.event("ready_without_paste", j.id, j.bytes)
	} else {
		e.event("complete", j.id, j.bytes)
	}
	e.send(exchangeMessage{Type: "transfer.complete", JobID: j.id, Bytes: j.bytes})
}
func (e *exchangeEngine) failReceive(j *exchangeReceiveJob, err error) {
	e.mu.Lock()
	if e.receiving == j {
		j.stop()
		e.receiving = nil
		e.receivingActive.Store(false)
	}
	e.mu.Unlock()
	e.event("failed", j.id, j.bytes)
	e.send(exchangeMessage{Type: "transfer.failed", JobID: j.id, Reason: "data_validation_failed"})
}
func validExchangeID(s string) bool {
	if len(s) != 48 {
		return false
	}
	for _, r := range s {
		if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'f') {
			return false
		}
	}
	return true
}
func exchangeVersionString(fi os.FileInfo) string {
	return fmt.Sprintf("%d:%d", fi.Size(), fi.ModTime().UnixNano())
}

// Called with e.mu held. A Mac snapshot can be pending in a slow native provider.
func (e *exchangeEngine) sourceFresh() bool {
	if state, ok := e.clipboard.(interface{ ready() bool }); ok && !state.ready() {
		return false
	}
	return e.generation == e.clipboard.generation()
}
