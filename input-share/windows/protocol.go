package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"sync"
)

// MonitorInfo describes a single physical display inside the normalized 0-based virtual desktop.
type MonitorInfo struct {
	ID         string  `json:"id"`
	Name       string  `json:"name"`
	X          int     `json:"x"`
	Y          int     `json:"y"`
	Width      int     `json:"width"`
	Height     int     `json:"height"`
	DPI        float64 `json:"dpi"`
	Primary    bool    `json:"primary"`
	DevicePath string  `json:"devicePath,omitempty"`
	Model      string  `json:"model,omitempty"`
	WidthMM    int     `json:"widthMM,omitempty"`
	HeightMM   int     `json:"heightMM,omitempty"`
}

// EdgeBridge describes a shared boundary segment between one Windows monitor edge and a Mac screen edge.
type EdgeBridge struct {
	MacScreenID uint32  `json:"macScreenId"`
	MonitorID   string  `json:"monitorId"`
	WinEdge     string  `json:"winEdge"`
	WinMin      float64 `json:"winMin"`
	WinMax      float64 `json:"winMax"`
	MacEdge     string  `json:"macEdge"`
	MacMin      float64 `json:"macMin"`
	MacMax      float64 `json:"macMax"`
}

// Message represents a single JSON-line packet exchanged between Mac and Windows.
type Message struct {
	ExchangeSession string   `json:"exchangeSession,omitempty"`
	ExchangeToken   string   `json:"exchangeToken,omitempty"`
	Lane            string   `json:"lane,omitempty"`
	Type            string   `json:"type"`
	Source          string   `json:"source,omitempty"`
	TargetScreen    uint32   `json:"targetScreen,omitempty"`
	TokenRequired   bool     `json:"tokenRequired,omitempty"`
	Profile         string   `json:"profile,omitempty"`
	RequestID       uint64   `json:"requestId,omitempty"`
	Success         bool     `json:"success,omitempty"`
	Message         string   `json:"message,omitempty"`
	SharedMonitor   string   `json:"sharedMonitor,omitempty"`
	SwitchInput     bool     `json:"switchInput,omitempty"`
	InputSource     uint32   `json:"inputSource,omitempty"`
	DisplayInputs   []uint32 `json:"displayInputs,omitempty"`
	SharingEnabled  *bool    `json:"sharingEnabled,omitempty"`

	// Handshake / status
	Protocol        int           `json:"protocol,omitempty"`
	Token           string        `json:"token,omitempty"`
	DeviceID        string        `json:"deviceId,omitempty"`
	DeviceName      string        `json:"deviceName,omitempty"`
	NativeCursor    bool          `json:"nativeCursor,omitempty"`
	EdgeOverlay     bool          `json:"edgeOverlay,omitempty"`
	Width           float64       `json:"width,omitempty"`
	Height          float64       `json:"height,omitempty"`
	DPI             float64       `json:"dpi,omitempty"`
	Locked          bool          `json:"locked,omitempty"`
	Elevated        bool          `json:"elevated,omitempty"`
	Monitors        []MonitorInfo `json:"monitors,omitempty"`
	TargetMonitor   string        `json:"targetMonitor,omitempty"`
	Bridges         []EdgeBridge  `json:"bridges,omitempty"`
	IgnoredMonitors *[]string     `json:"ignoredMonitors,omitempty"`

	// Ping / Pong
	ID uint64 `json:"id,omitempty"`

	// Session / epoch
	Epoch uint64 `json:"epoch,omitempty"`
	Seq   uint64 `json:"seq,omitempty"`

	// Coordinates / motion
	X       float64 `json:"x,omitempty"`
	Y       float64 `json:"y,omitempty"`
	DX      float64 `json:"dx,omitempty"`
	DY      float64 `json:"dy,omitempty"`
	Buttons int     `json:"buttons,omitempty"`

	// Edge transition
	Edge     string  `json:"edge,omitempty"`
	Position float64 `json:"position,omitempty"`
	Tilt     float64 `json:"tilt,omitempty"`
	Phase    string  `json:"phase,omitempty"`
	Progress float64 `json:"progress,omitempty"`

	// Reason (rejected / revoked)
	Reason string `json:"reason,omitempty"`

	// Keyboard HID report (8 bytes)
	Report      []int `json:"report,omitempty"`
	RepeatUsage int   `json:"repeatUsage,omitempty"`
}

// LineConn wraps JSON-lines framing over an io.ReadWriteCloser.
type LineConn struct {
	rwc    io.ReadWriteCloser
	reader *bufio.Reader
	mu     sync.Mutex
}

func NewLineConn(rwc io.ReadWriteCloser) *LineConn {
	return &LineConn{
		rwc:    rwc,
		reader: bufio.NewReaderSize(rwc, 32*1024),
	}
}

func (c *LineConn) Send(msg Message) error {
	data, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	if len(data) > 4096 {
		return fmt.Errorf("message too large: %d bytes", len(data))
	}
	data = append(data, '\n')
	c.mu.Lock()
	defer c.mu.Unlock()
	_, err = c.rwc.Write(data)
	return err
}

func (c *LineConn) Receive() (Message, error) {
	line, err := c.reader.ReadSlice('\n')
	if err != nil {
		return Message{}, err
	}
	if len(line) > 8192 {
		return Message{}, fmt.Errorf("incoming message too large: %d bytes", len(line))
	}
	var msg Message
	if err := json.Unmarshal(line, &msg); err != nil {
		return Message{}, err
	}
	return msg, nil
}

func (c *LineConn) Close() error {
	return c.rwc.Close()
}
