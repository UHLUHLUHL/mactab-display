package main

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"sync"
	"time"
)

const exchangeVersion = 1
const exchangeChunk = 64 * 1024
const exchangeJSONLimit = 64 * 1024
const exchangePreviewLimit = 256 * 1024

type exchangeOffer struct {
	ID       string         `json:"offerId"`
	Origin   string         `json:"originPeer"`
	Revision uint64         `json:"clipboardRevision"`
	Kind     string         `json:"kind"`
	Roots    []exchangeRoot `json:"roots,omitempty"`
	Bytes    uint64         `json:"bytes,omitempty"`
}
type exchangeRoot struct {
	Name      string `json:"name"`
	Directory bool   `json:"directory,omitempty"`
}
type exchangeEntry struct {
	ID        uint64 `json:"entryId"`
	Path      string `json:"relativePath"`
	Directory bool   `json:"directory,omitempty"`
	Size      uint64 `json:"sizeBytes"`
	Version   string `json:"contentVersion,omitempty"`
}
type exchangeMessage struct {
	Activation   string         `json:"activationId,omitempty"`
	Type         string         `json:"type"`
	Version      int            `json:"exchangeVersion,omitempty"`
	Session      string         `json:"peerSessionId,omitempty"`
	MessageID    string         `json:"messageId,omitempty"`
	Offer        *exchangeOffer `json:"offer,omitempty"`
	OfferID      string         `json:"offerId,omitempty"`
	JobID        string         `json:"jobId,omitempty"`
	Entry        *exchangeEntry `json:"entry,omitempty"`
	EntryID      uint64         `json:"entryId,omitempty"`
	Offset       uint64         `json:"offset,omitempty"`
	Digest       string         `json:"digest,omitempty"`
	Bytes        uint64         `json:"bytes,omitempty"`
	Reason       string         `json:"reason,omitempty"`
	Enabled      *bool          `json:"enabled,omitempty"`
	Capabilities []string       `json:"capabilities,omitempty"`
}
type exchangeFrame struct {
	Message exchangeMessage
	Payload []byte
}

// An 8-byte length prefix is checked before allocating. Control/preview and
// bulk have different payload budgets and never use the input writer.
type exchangeConn struct {
	net.Conn
	reader     *bufio.Reader
	maxPayload uint32
	writeMu    sync.Mutex
}

func newExchangeConn(c net.Conn, reader *bufio.Reader, bulk bool) *exchangeConn {
	limit := uint32(exchangePreviewLimit)
	if bulk {
		limit = exchangeChunk
	}
	if reader == nil {
		reader = bufio.NewReaderSize(c, exchangeChunk)
	}
	return &exchangeConn{Conn: c, reader: reader, maxPayload: limit}
}
func (c *exchangeConn) read() (exchangeFrame, error) {
	var prefix [8]byte
	if _, err := io.ReadFull(c.reader, prefix[:]); err != nil {
		return exchangeFrame{}, err
	}
	h, p := binary.BigEndian.Uint32(prefix[:4]), binary.BigEndian.Uint32(prefix[4:])
	if h == 0 || h > exchangeJSONLimit || p > c.maxPayload {
		return exchangeFrame{}, errors.New("exchange_frame_limit")
	}
	header := make([]byte, h)
	if _, err := io.ReadFull(c.reader, header); err != nil {
		return exchangeFrame{}, err
	}
	var m exchangeMessage
	if err := json.Unmarshal(header, &m); err != nil {
		return exchangeFrame{}, errors.New("exchange_header_invalid")
	}
	payload := make([]byte, p)
	_, err := io.ReadFull(c.reader, payload)
	return exchangeFrame{m, payload}, err
}
func (c *exchangeConn) write(m exchangeMessage, payload []byte) error {
	h, err := json.Marshal(m)
	if err != nil {
		return err
	}
	if len(h) > exchangeJSONLimit || len(payload) > int(c.maxPayload) {
		return errors.New("exchange_frame_limit")
	}
	var prefix [8]byte
	binary.BigEndian.PutUint32(prefix[:4], uint32(len(h)))
	binary.BigEndian.PutUint32(prefix[4:], uint32(len(payload)))
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	_ = c.SetWriteDeadline(time.Now().Add(3 * time.Second))
	for _, b := range [][]byte{prefix[:], h, payload} {
		if _, err = io.Copy(c, bytes.NewReader(b)); err != nil {
			return err
		}
	}
	return nil
}

func exchangeID() string {
	var b [24]byte
	if _, e := rand.Read(b[:]); e != nil {
		panic(e)
	}
	return hex.EncodeToString(b[:])
}
