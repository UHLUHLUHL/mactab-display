package main

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type fakeExchangeClipboard struct {
	refreshing   atomic.Bool
	blockApply   <-chan struct{}
	applyStarted chan struct{}
	mu           sync.Mutex
	serial       uint64
	next         *localClipboard
	applied      chan readyClipboard
}

func (f *fakeExchangeClipboard) generation() uint64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.serial
}
func (f *fakeExchangeClipboard) read() (localClipboard, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.next == nil {
		return localClipboard{}, false
	}
	c := *f.next
	f.next = nil
	return c, true
}
func (f *fakeExchangeClipboard) apply(r readyClipboard) (uint64, error) {
	f.mu.Lock()
	block, started := f.blockApply, f.applyStarted
	f.mu.Unlock()
	if block != nil {
		select {
		case started <- struct{}{}:
		default:
		}
		select {
		case <-block:
		case <-r.Cancel:
			return f.generation(), errors.New("cancelled")
		}
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	if r.ExpectedGeneration != f.serial {
		return f.serial, errors.New("new_local_copy")
	}
	if r.Kind != "replay" {
		f.serial++
	}
	f.applied <- r
	return f.serial, nil
}
func (f *fakeExchangeClipboard) close() {}
func (f *fakeExchangeClipboard) copy(c localClipboard) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.serial++
	c.Generation = f.serial
	f.next = &c
	f.refreshing.Store(false)
}
func exchangePair(t *testing.T) (*exchangeEngine, *exchangeEngine, *fakeExchangeClipboard, *fakeExchangeClipboard) {
	t.Helper()
	a, b := net.Pipe()
	c, d := net.Pipe()
	ca := &fakeExchangeClipboard{serial: 1, applied: make(chan readyClipboard, 8)}
	cb := &fakeExchangeClipboard{serial: 1, applied: make(chan readyClipboard, 8)}
	left := newExchangeEngineAt(newExchangeConn(a, nil, false), newExchangeConn(c, nil, true), "test-session", "left", "right", ca, t.TempDir())
	right := newExchangeEngineAt(newExchangeConn(b, nil, false), newExchangeConn(d, nil, true), "test-session", "right", "left", cb, t.TempDir())
	left.onEvent = func(string, string, uint64) {}
	right.onEvent = left.onEvent
	go left.run()
	go right.run()
	left.setEnabled(true)
	right.setEnabled(true)
	t.Cleanup(func() { left.close(); right.close() })
	return left, right, ca, cb
}
func waitExchange(t *testing.T, check func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if check() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("exchange condition timed out")
}
func waitOffer(t *testing.T, source, target *exchangeEngine) {
	waitExchange(t, func() bool {
		source.mu.Lock()
		id := source.current
		source.mu.Unlock()
		target.mu.Lock()
		_, ok := target.remote[id]
		target.mu.Unlock()
		return id != "" && ok
	})
}
func waitApplied(t *testing.T, c *fakeExchangeClipboard) readyClipboard {
	t.Helper()
	select {
	case r := <-c.applied:
		return r
	case <-time.After(4 * time.Second):
		t.Fatal("clipboard was not applied")
		return readyClipboard{}
	}
}
func TestExchangeFilesRoundTripPreservesRootsAndOriginal(t *testing.T) {
	a, b, ca, cb := exchangePair(t)
	root := filepath.Join(t.TempDir(), "한글 폴더")
	if err := os.MkdirAll(filepath.Join(root, "빈 폴더"), 0700); err != nil {
		t.Fatal(err)
	}
	original := bytes.Repeat([]byte("data\x00\xff"), 20000)
	os.WriteFile(filepath.Join(root, "내용.txt"), original, 0600)
	os.WriteFile(filepath.Join(root, "empty"), nil, 0600)
	ca.copy(localClipboard{Kind: "files", Paths: []string{root}})
	waitOffer(t, a, b)
	a.leaving()
	b.entering()
	waitExchange(t, b.pasteReady.Load)
	if !b.paste(10) {
		t.Fatal("file paste not claimed")
	}
	r := waitApplied(t, cb)
	if len(r.Paths) != 1 || filepath.Base(r.Paths[0]) != "한글 폴더" {
		t.Fatalf("roots not preserved: %v", r.Paths)
	}
	data, err := os.ReadFile(filepath.Join(r.Paths[0], "내용.txt"))
	if err != nil || !bytes.Equal(data, original) {
		t.Fatal("file content mismatch")
	}
	if fi, err := os.Stat(filepath.Join(r.Paths[0], "빈 폴더")); err != nil || !fi.IsDir() {
		t.Fatal("empty folder missing")
	}
	if fi, err := os.Stat(filepath.Join(r.Paths[0], "empty")); err != nil || fi.Size() != 0 {
		t.Fatal("empty file missing")
	}
	data, _ = os.ReadFile(filepath.Join(root, "내용.txt"))
	if !bytes.Equal(data, original) {
		t.Fatal("source changed")
	}
}
func TestExchangeTextAndOriginEcho(t *testing.T) {
	a, b, ca, cb := exchangePair(t)
	text := []byte("  한글\r\nline 2\n  ")
	path := filepath.Join(t.TempDir(), "clipboard")
	os.WriteFile(path, text, 0600)
	ca.copy(localClipboard{Kind: "text", ContentPath: path})
	waitOffer(t, a, b)
	a.leaving()
	b.entering()
	r := waitApplied(t, cb)
	data, err := os.ReadFile(r.ContentPath)
	if err != nil || !bytes.Equal(data, text) {
		t.Fatal("clipboard content changed")
	}
	waitExchange(t, func() bool { b.mu.Lock(); defer b.mu.Unlock(); return b.generation == cb.generation() })
	b.mu.Lock()
	count := len(b.selections)
	b.mu.Unlock()
	if count != 0 {
		t.Fatal("remote clipboard rebroadcast as local")
	}
}
func TestExchangeLocalCopyWinsAndDoesNotPasteStaleRemote(t *testing.T) {
	a, b, ca, cb := exchangePair(t)
	root := filepath.Join(t.TempDir(), "a.txt")
	os.WriteFile(root, []byte("old"), 0600)
	ca.copy(localClipboard{Kind: "files", Paths: []string{root}})
	waitOffer(t, a, b)
	a.leaving()
	b.entering()
	waitExchange(t, b.pasteReady.Load)
	cb.copy(localClipboard{Kind: "unsupported"})
	b.paste(12)
	r := waitApplied(t, cb)
	if r.Kind != "replay" {
		t.Fatal("new local copy was overwritten")
	}
}
func TestExchangeQueuedPasteCannotReplayRevokedClipboard(t *testing.T) {
	for _, scenario := range []string{"revoked", "new_local_copy", "cancelled"} {
		t.Run(scenario, func(t *testing.T) {
			clipboard := &fakeExchangeClipboard{serial: 41, applied: make(chan readyClipboard, 1)}
			e := &exchangeEngine{clipboard: clipboard, enabled: true, pastes: make(chan exchangePasteRequest, 1)}
			e.onEvent = func(string, string, uint64) {}
			e.pendingExpected.Store(41)
			e.pasteReady.Store(true)
			if !e.paste(99) {
				t.Fatal("pending shortcut was not deferred")
			}
			e.receiveControl(exchangeMessage{Type: "clipboard.revoke"})
			if scenario != "revoked" {
				clipboard.copy(localClipboard{Kind: "unsupported"})
			}
			if scenario == "cancelled" {
				e.cancelJobs()
			}
			e.processPaste(<-e.pastes)
			select {
			case ready := <-clipboard.applied:
				if scenario != "new_local_copy" || ready.Kind != "replay" || ready.ExpectedGeneration != 42 || ready.PasteTarget != 99 {
					t.Fatal("revoked or cancelled shortcut replayed stale clipboard")
				}
			default:
				if scenario == "new_local_copy" {
					t.Fatal("new local copy was not preserved for paste")
				}
			}
		})
	}
}
func TestExchangeCancelledActivationCannotStartTransfer(t *testing.T) {
	id, activation := exchangeID(), exchangeID()
	e := &exchangeEngine{enabled: true, clipboard: &fakeExchangeClipboard{serial: 1}, waitActivation: activation, waitGeneration: 1,
		remote: map[string]remoteSelection{id: {offer: exchangeOffer{ID: id, Kind: "text"}, observed: 1}}}
	e.onEvent = func(string, string, uint64) {}
	e.cancelJobs()
	e.receiveControl(exchangeMessage{Type: "clipboard.activate", OfferID: id, Activation: activation})
	if e.pending != nil || e.receiving != nil || e.pasteReady.Load() {
		t.Fatal("late activation restarted a cancelled paste")
	}
}
func TestExchangeRejectsUnselectedCapabilitiesAndPaths(t *testing.T) {
	for _, p := range []string{"../secret", "/etc/passwd", "C:/x", "a/../../b", "a\\b", "CON.txt", "a/", "a/..", "name.", "a/NUL", "a//b", "a\x00b"} {
		if validExchangePath(p) {
			t.Errorf("unsafe path accepted: %q", p)
		}
	}
	for _, p := range []string{"한글 폴더/파일.txt", "empty", "a/b/c"} {
		if !validExchangePath(p) {
			t.Errorf("valid path rejected: %s", p)
		}
	}
	a, _, _, _ := exchangePair(t)
	a.serveSelection(exchangeID(), exchangeID())
	a.mu.Lock()
	busy := a.sending != nil
	a.mu.Unlock()
	if busy {
		t.Fatal("unselected capability served")
	}
}
func TestExchangeFrameRejectsLengthBeforeAllocation(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	var prefix [8]byte
	binary.BigEndian.PutUint32(prefix[:], exchangeJSONLimit+1)
	go func() { b.Write(prefix[:]) }()
	_, err := newExchangeConn(a, nil, true).read()
	if err == nil {
		t.Fatal("oversized header accepted")
	}
}
func TestExchangeDigestFailureCleansPartial(t *testing.T) {
	stage := filepath.Join(t.TempDir(), ".partial")
	os.Mkdir(stage, 0700)
	j := &exchangeReceiveJob{id: exchangeID(), offer: exchangeOffer{Kind: "files", Roots: []exchangeRoot{{Name: "a"}}}, stage: stage, seen: map[string]bool{}, cancel: make(chan struct{})}
	if err := j.consume(exchangeMessage{Type: "manifest.page", Entry: &exchangeEntry{ID: 1, Path: "a", Size: 3}}, nil); err != nil {
		t.Fatal(err)
	}
	if err := j.consume(exchangeMessage{Type: "file.chunk", EntryID: 1}, []byte("abc")); err != nil {
		t.Fatal(err)
	}
	if err := j.consume(exchangeMessage{Type: "file.end", EntryID: 1, Bytes: 3, Digest: "bad"}, nil); err == nil {
		t.Fatal("bad digest accepted")
	}
	j.stop()
	if _, err := os.Stat(stage); !os.IsNotExist(err) {
		t.Fatal("partial not removed")
	}
}
func TestExchangeCancellationDoesNotDeleteSource(t *testing.T) {
	a, b, ca, _ := exchangePair(t)
	root := filepath.Join(t.TempDir(), "large")
	f, _ := os.Create(root)
	f.Truncate(32 * 1024 * 1024)
	f.Close()
	ca.copy(localClipboard{Kind: "files", Paths: []string{root}})
	waitOffer(t, a, b)
	a.leaving()
	b.entering()
	waitExchange(t, b.pasteReady.Load)
	b.paste(10)
	waitExchange(t, func() bool { b.mu.Lock(); defer b.mu.Unlock(); return b.receiving != nil })
	b.cancelJobs()
	waitExchange(t, func() bool { b.mu.Lock(); defer b.mu.Unlock(); return b.receiving == nil })
	if fi, err := os.Stat(root); err != nil || fi.Size() != 32*1024*1024 {
		t.Fatal("source removed on cancel")
	}
}
func TestExchangeRejectsCaseCollisionAndOutOfOrderChunks(t *testing.T) {
	stage := t.TempDir()
	j := &exchangeReceiveJob{offer: exchangeOffer{Kind: "files", Roots: []exchangeRoot{{Name: "dir", Directory: true}}}, stage: stage, seen: map[string]bool{}, cancel: make(chan struct{})}
	if err := j.consume(exchangeMessage{Type: "manifest.page", Entry: &exchangeEntry{ID: 1, Path: "dir", Directory: true}}, nil); err != nil {
		t.Fatal(err)
	}
	if err := j.consume(exchangeMessage{Type: "manifest.page", Entry: &exchangeEntry{ID: 2, Path: "dir/a", Size: 3}}, nil); err != nil {
		t.Fatal(err)
	}
	if err := j.consume(exchangeMessage{Type: "file.chunk", EntryID: 2, Offset: 1}, []byte("x")); err == nil {
		t.Fatal("out-of-order chunk accepted")
	}
	j.stop()
}
func TestExchangeFrameRoundTripHandlesBinary(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	left, right := newExchangeConn(a, nil, true), newExchangeConn(b, nil, true)
	payload := []byte{0, 10, 255, 13, 0}
	go left.write(exchangeMessage{Type: "file.chunk", Offset: 123}, payload)
	f, err := right.read()
	if err != nil || f.Message.Offset != 123 || !bytes.Equal(f.Payload, payload) {
		t.Fatal("binary frame mismatch")
	}
	a.Close()
	if _, err = right.read(); err != io.EOF {
		t.Fatalf("expected EOF, got %v", err)
	}
}

func (f *fakeExchangeClipboard) ready() bool { return !f.refreshing.Load() }
func TestExchangeImmediatePasteWaitsForFreshSourceSnapshot(t *testing.T) {
	a, b, ca, cb := exchangePair(t)
	old := filepath.Join(t.TempDir(), "old")
	os.WriteFile(old, []byte("old"), 0600)
	ca.copy(localClipboard{Kind: "text", ContentPath: old})
	waitOffer(t, a, b)
	ca.mu.Lock()
	ca.serial++
	ca.next = nil
	ca.refreshing.Store(true)
	ca.mu.Unlock()
	b.entering()
	if !b.paste(55) {
		t.Fatal("rapid paste not intercepted")
	}
	fresh := filepath.Join(t.TempDir(), "new")
	os.WriteFile(fresh, []byte("fresh source snapshot"), 0600)
	ca.copy(localClipboard{Kind: "text", ContentPath: fresh})
	r := waitApplied(t, cb)
	data, _ := os.ReadFile(r.ContentPath)
	if string(data) != "fresh source snapshot" || r.PasteTarget != 55 {
		t.Fatal("rapid paste used stale data or lost target")
	}
}
func TestExchangeCancelDuringNativePreparationDoesNotPaste(t *testing.T) {
	a, b, ca, cb := exchangePair(t)
	blocked := make(chan struct{})
	started := make(chan struct{}, 1)
	cb.mu.Lock()
	cb.blockApply = blocked
	cb.applyStarted = started
	cb.mu.Unlock()
	path := filepath.Join(t.TempDir(), "data")
	os.WriteFile(path, []byte("fixture"), 0600)
	ca.copy(localClipboard{Kind: "text", ContentPath: path})
	waitOffer(t, a, b)
	b.entering()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("native preparation not reached")
	}
	b.cancelJobs()
	waitExchange(t, func() bool { b.mu.Lock(); defer b.mu.Unlock(); return b.receiving == nil })
	select {
	case <-cb.applied:
		t.Fatal("cancelled native preparation pasted data")
	default:
	}
}

func TestExchangeNativeApplySnapshotCannotEchoBeforeAcknowledgement(t *testing.T) {
	id := exchangeID()
	e := &exchangeEngine{enabled: true, generation: 1, current: "previous-local", selections: map[string]*localSelection{}, receiving: &exchangeReceiveJob{offer: exchangeOffer{ID: id}}}
	e.offerLocal(localClipboard{Generation: 2, Kind: "text", OriginOffer: id})
	if e.generation != 2 || e.current != id || len(e.selections) != 0 {
		t.Fatal("remote apply was rebroadcast as a new local clipboard offer")
	}
}
