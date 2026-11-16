package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"hash"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

func exchangePathKey(p string) string { return strings.ToLower(p) }
func validExchangePath(p string) bool {
	if p == "" || len(p) > 4096 || !utf8.ValidString(p) || strings.ContainsAny(p, "\\\x00") || strings.HasPrefix(p, "/") {
		return false
	}
	for _, part := range strings.Split(p, "/") {
		if part == "" || part == "." || part == ".." || len([]rune(part)) > 240 || strings.ContainsAny(part, "<>:\"|?*") || strings.TrimRight(part, ". ") != part {
			return false
		}
		for _, r := range part {
			if r < 32 {
				return false
			}
		}
		stem := strings.ToUpper(strings.SplitN(part, ".", 2)[0])
		if stem == "CON" || stem == "PRN" || stem == "AUX" || stem == "NUL" || len(stem) == 4 && (strings.HasPrefix(stem, "COM") || strings.HasPrefix(stem, "LPT")) && stem[3] >= '1' && stem[3] <= '9' {
			return false
		}
	}
	return true
}

type exchangeSendJob struct {
	id     string
	cancel chan struct{}
	once   sync.Once
}

func (j *exchangeSendJob) stop() { j.once.Do(func() { close(j.cancel) }) }

type exchangeReceiveJob struct {
	mu                     sync.Mutex
	id                     string
	offer                  exchangeOffer
	expected, target       uint64
	stage                  string
	seen                   map[string]bool
	roots                  map[string]bool
	entries, lastID, bytes uint64
	file                   *os.File
	fileEntry              exchangeEntry
	fileBytes              uint64
	digest                 hash.Hash
	cancel                 chan struct{}
	once                   sync.Once
}

func (j *exchangeReceiveJob) stop() {
	j.once.Do(func() {
		close(j.cancel)
		j.mu.Lock()
		defer j.mu.Unlock()
		if j.file != nil {
			j.file.Close()
			j.file = nil
		}
		os.RemoveAll(j.stage)
	})
}
func (e *exchangeEngine) serveSelection(offerID, id string) {
	if !validExchangeID(id) {
		return
	}
	e.mu.Lock()
	s := e.selections[offerID]
	if !e.enabled || s == nil || s.expired || e.sending != nil || e.completed[id] {
		e.mu.Unlock()
		e.send(exchangeMessage{Type: "transfer.failed", JobID: id, Reason: "selection_unavailable"})
		return
	}
	j := &exchangeSendJob{id: id, cancel: make(chan struct{})}
	e.sending = j
	e.sendingActive.Store(true)
	s.refs++
	e.mu.Unlock()
	defer func() {
		e.mu.Lock()
		s.refs--
		if s.expired && s.refs == 0 {
			delete(e.selections, offerID)
		}
		if e.sending == j {
			e.sending = nil
			e.sendingActive.Store(false)
		}
		if len(e.completed) >= 128 {
			e.completed = map[string]bool{}
		}
		e.completed[id] = true
		e.mu.Unlock()
	}()
	write := func(m exchangeMessage, data []byte) error {
		select {
		case <-j.cancel:
			return errors.New("cancelled")
		case <-e.done:
			return errors.New("disconnected")
		default:
		}
		m.Version = exchangeVersion
		m.Session = e.session
		m.JobID = id
		return e.bulk.write(m, data)
	}
	e.event("preparing", id, 0)
	var sentBytes uint64
	lastProgress := time.Time{}
	var seq uint64
	sendPath := func(path, relative string, fi os.FileInfo) error {
		if !validExchangePath(relative) || fi.Mode()&os.ModeSymlink != 0 || (!fi.IsDir() && !fi.Mode().IsRegular()) {
			return errors.New("unsupported_entry")
		}
		seq++
		if seq > 100000 {
			return errors.New("entry_limit")
		}
		entry := exchangeEntry{ID: seq, Path: relative, Directory: fi.IsDir(), Size: uint64(fi.Size()), Version: exchangeVersionString(fi)}
		if fi.IsDir() {
			entry.Size = 0
			return write(exchangeMessage{Type: "manifest.page", Entry: &entry}, nil)
		}
		if err := write(exchangeMessage{Type: "manifest.page", Entry: &entry}, nil); err != nil {
			return err
		}
		file, err := os.Open(path)
		if err != nil {
			return errors.New("source_unreadable")
		}
		defer file.Close()
		opened, err := file.Stat()
		if err != nil || !os.SameFile(fi, opened) || exchangeVersionString(fi) != exchangeVersionString(opened) {
			return errors.New("source_changed")
		}
		sum := sha256.New()
		buf := make([]byte, exchangeChunk)
		var offset uint64
		for {
			n, readErr := file.Read(buf)
			if n > 0 {
				if uint64(n) > entry.Size-offset {
					return errors.New("source_changed")
				}
				sum.Write(buf[:n])
				if err := write(exchangeMessage{Type: "file.chunk", EntryID: seq, Offset: offset}, buf[:n]); err != nil {
					return err
				}
				offset += uint64(n)
				sentBytes += uint64(n)
				if time.Since(lastProgress) > 100*time.Millisecond {
					lastProgress = time.Now()
					e.event("progress", id, sentBytes)
					e.send(exchangeMessage{Type: "transfer.progress", JobID: id, Bytes: sentBytes})
				}
				// One chunk buffered and 8 MiB/s maximum. Separate sockets do
				// not remove contention on the same Wi-Fi airtime.
				wait := time.NewTimer(time.Duration(n) * time.Second / (8 * 1024 * 1024))
				select {
				case <-wait.C:
				case <-j.cancel:
					wait.Stop()
					return errors.New("cancelled")
				case <-e.done:
					wait.Stop()
					return errors.New("disconnected")
				}
			}
			if readErr == io.EOF {
				break
			}
			if readErr != nil {
				return errors.New("source_unreadable")
			}
		}
		final, err := file.Stat()
		if err != nil || offset != entry.Size || exchangeVersionString(fi) != exchangeVersionString(final) {
			return errors.New("source_changed")
		}
		return write(exchangeMessage{Type: "file.end", EntryID: seq, Bytes: offset, Digest: hex.EncodeToString(sum.Sum(nil))}, nil)
	}
	var err error
	if s.clip.Kind == "files" {
		for _, p := range s.clip.Paths {
			root := filepath.Base(p)
			err = filepath.WalkDir(p, func(path string, d os.DirEntry, walkErr error) error {
				if walkErr != nil {
					return errors.New("source_unreadable")
				}
				fi, x := os.Lstat(path)
				if x != nil {
					return errors.New("source_unreadable")
				}
				rel, x := filepath.Rel(p, path)
				if x != nil {
					return x
				}
				name := root
				if rel != "." {
					name += "/" + filepath.ToSlash(rel)
				}
				return sendPath(path, name, fi)
			})
			if err != nil {
				break
			}
		}
	} else {
		fi, x := os.Lstat(s.clip.ContentPath)
		err = x
		if err == nil && uint64(fi.Size()) == s.offer.Bytes {
			err = sendPath(s.clip.ContentPath, "clipboard", fi)
		} else if err == nil {
			err = errors.New("source_changed")
		}
	}
	if err != nil {
		select {
		case <-j.cancel:
			e.event("cancelled", id, 0)
			e.send(exchangeMessage{Type: "transfer.cancel", JobID: id})
		default:
			e.event("failed", id, 0)
			e.send(exchangeMessage{Type: "transfer.failed", JobID: id, Reason: "source_unavailable_or_changed"})
		}
		return
	}
	_ = write(exchangeMessage{Type: "transfer.end", Bytes: seq}, nil)
}
func (e *exchangeEngine) readBulk() {
	for {
		f, err := e.bulk.read()
		if err != nil {
			e.close()
			return
		}
		m := f.Message
		if m.Session != e.session || m.Version != exchangeVersion {
			e.close()
			return
		}
		e.mu.Lock()
		j := e.receiving
		e.mu.Unlock()
		if j == nil || j.id != m.JobID {
			continue
		}
		if m.Type == "transfer.end" {
			j.mu.Lock()
			valid := len(f.Payload) == 0 && j.file == nil && j.entries > 0 && j.entries == m.Bytes
			if j.offer.Kind == "files" {
				valid = valid && len(j.roots) == len(j.offer.Roots)
			} else {
				valid = valid && j.entries == 1 && j.bytes == j.offer.Bytes
			}
			j.mu.Unlock()
			if !valid {
				e.failReceive(j, errors.New("manifest_incomplete"))
			} else {
				e.finish(j)
			}
			continue
		}
		if err := j.consume(m, f.Payload); err != nil {
			e.failReceive(j, err)
		}
	}
}
func (j *exchangeReceiveJob) consume(m exchangeMessage, payload []byte) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	select {
	case <-j.cancel:
		return errors.New("cancelled")
	default:
	}
	switch m.Type {
	case "manifest.page":
		entry := m.Entry
		if len(payload) != 0 || entry == nil || j.file != nil || entry.ID != j.lastID+1 || entry.ID > 100000 || !validExchangePath(entry.Path) || entry.Size > uint64(1<<63-1) {
			return errors.New("manifest_invalid")
		}
		root := strings.SplitN(entry.Path, "/", 2)[0]
		rootOK := false
		if j.offer.Kind == "files" {
			for _, r := range j.offer.Roots {
				if r.Name == root {
					rootOK = true
					if entry.Path == root && entry.Directory != r.Directory {
						return errors.New("root_type_changed")
					}
				}
			}
		} else {
			rootOK = entry.Path == "clipboard" && !entry.Directory && entry.Size == j.offer.Bytes
		}
		if !rootOK {
			return errors.New("selection_escape")
		}
		key := exchangePathKey(entry.Path)
		if j.seen[key] {
			return errors.New("name_collision")
		}
		j.seen[key] = true
		if j.roots == nil {
			j.roots = map[string]bool{}
		}
		if entry.Path == root {
			j.roots[root] = true
		}
		dest := filepath.Join(j.stage, filepath.FromSlash(entry.Path))
		if entry.Directory {
			if entry.Size != 0 {
				return errors.New("directory_size")
			}
			if err := os.Mkdir(dest, 0700); err != nil {
				return errors.New("directory_unavailable")
			}
		} else {
			file, err := os.OpenFile(dest+".partial", os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
			if err != nil {
				return errors.New("file_unavailable")
			}
			j.file = file
			j.fileEntry = *entry
			j.fileBytes = 0
			j.digest = sha256.New()
		}
		j.entries++
		j.lastID = entry.ID
	case "file.chunk":
		if j.file == nil || m.EntryID != j.fileEntry.ID || m.Offset != j.fileBytes || len(payload) == 0 || uint64(len(payload)) > j.fileEntry.Size-j.fileBytes {
			return errors.New("chunk_invalid")
		}
		if _, err := j.file.Write(payload); err != nil {
			return errors.New("disk_write_failed")
		}
		j.digest.Write(payload)
		j.fileBytes += uint64(len(payload))
		j.bytes += uint64(len(payload))
	case "file.end":
		if len(payload) != 0 || j.file == nil || m.EntryID != j.fileEntry.ID || j.fileBytes != j.fileEntry.Size || m.Bytes != j.fileBytes || m.Digest != hex.EncodeToString(j.digest.Sum(nil)) {
			return errors.New("file_digest_mismatch")
		}
		if err := j.file.Sync(); err != nil {
			return errors.New("disk_sync_failed")
		}
		if err := j.file.Close(); err != nil {
			return err
		}
		j.file = nil
		dest := filepath.Join(j.stage, filepath.FromSlash(j.fileEntry.Path))
		if _, err := os.Lstat(dest); !os.IsNotExist(err) {
			return errors.New("name_collision")
		}
		if err := os.Rename(dest+".partial", dest); err != nil {
			return errors.New("cache_commit_failed")
		}
	default:
		return errors.New("bulk_type_invalid")
	}
	return nil
}
