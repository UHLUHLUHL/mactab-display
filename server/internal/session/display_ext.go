package session

// TabletStats is the tablet's once-a-second stats message. Counters are
// cumulative for the session; the latency fields describe frames completed since the
// previous message and are zero when no frame completed or the clock is not synced.
type TabletStats struct {
	ConfigID        uint16  `json:"configId"`
	ReceiveFps      float64 `json:"receiveFps"`
	DecodeFps       float64 `json:"decodeFps"`
	DisplayFps      float64 `json:"displayFps"`
	LostPackets     uint64  `json:"lostPackets"`
	ReceivedPackets uint64  `json:"receivedPackets"`
	DeadlineFrames  uint64  `json:"deadlineFrames"`
	DecoderQueue    int     `json:"decoderQueue"`
	PanelHz         float64 `json:"panelHz"`
	ThermalStatus   int     `json:"thermalStatus"`
	ClockOffsetUs   int64   `json:"clockOffsetUs"`
	ClockUncertUs   int64   `json:"clockUncertaintyUs"`
	// Mac capture → last packet of the frame received, in µs (needs the clock offset).
	ArrivalP50Us int64 `json:"arrivalP50Us"`
	ArrivalP95Us int64 `json:"arrivalP95Us"`
	ArrivalMaxUs int64 `json:"arrivalMaxUs"`
	// Frame queued for the decoder → decoder output (tablet clock only). The rendered
	// callback reports the requested time, not the vsync, so render latency is not sent.
	DecodeP50Us int64 `json:"decodeP50Us"`
	DecodeP95Us int64 `json:"decodeP95Us"`
}

// StatsReceiver is an optional Display extension that receives every tablet stats message.
// It is called on the session goroutine and must not block.
type StatsReceiver interface {
	TabletStats(TabletStats)
}

// Reconfigurable is an optional Display extension. The session hands it a function that
// starts a configure handshake for a new config of the same session (6.3); the new config
// reaches Display.Activated once the tablet is ready for it. The function must not be
// called while holding a lock Activated takes.
type Reconfigurable interface {
	SetReconfigure(func(Config))
}

// Orientable is an optional Display extension for a tablet that turned between landscape
// and portrait (control message "orientation"). The display reshapes the monitor and
// reconfigures the session; it must not block for long, as it runs on the session goroutine.
type Orientable interface {
	SetPortrait(bool)
}
