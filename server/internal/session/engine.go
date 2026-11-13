// Package session runs a protocol v2 pen-tablet session on the Mac: the
// control connection (section 6), the input servers (section 4.1, 5) and
// the engine that orders pen input against config switches (6.1).
package session

import (
	"context"
	"errors"
	"sync/atomic"
	"time"

	"github.com/luke/android-mac/server/internal/pen"
	"github.com/luke/android-mac/server/internal/protov2"
	"github.com/luke/android-mac/server/internal/tablet"
)

// ActivateTimeout is how long activation waits for ready.lastStateSeq to
// arrive on the input connection before releasing everything (6.1 step 3).
const ActivateTimeout = time.Second

// ErrNoSession means the session ended or was replaced.
var ErrNoSession = errors.New("session: no such session")

// Config is one tablet-mode configuration (6.3 `config`).
type Config struct {
	ID       uint16
	Mode     string      // "tablet" (default when empty) or "extend"
	Display  tablet.Rect // target display in global points
	Rotation int         // target display rotation in degrees
	Area     tablet.Area
	Video    *VideoConfig // nil in tablet mode
}

// VideoConfig is the video part of an extend or mirror config (6.3).
type VideoConfig struct {
	Codec, Profile, Level string
	Width, Height, FPS    int
	Bitrate               int
	Content               tablet.Rect // video pixels showing the screen
}

func (c Config) mode() string {
	if c.Mode == "" {
		return "tablet"
	}
	return c.Mode
}

// Engine owns the pen processor. All pen input, activation and session
// changes run on one goroutine (Run), so input is processed in arrival
// order and config switches happen between messages.
type Engine struct {
	sink  pen.Sink
	apply func(Config) // called on the engine goroutine when a config becomes active

	// ActivateTimeout may be changed before Run (tests).
	ActivateTimeout time.Duration
	// NowMicros, if set before Run, is the Mac monotonic clock (the one clock pings
	// answer with) and enables the pen input latency log; messages need RecvUs.
	NowMicros func() int64

	clock clockOffset
	lat   latencyWindow // owned by Run

	in   chan protov2.Message
	cmd  chan func()
	quit chan struct{}
	done chan struct{}
	sid  atomic.Uint32

	// Owned by the Run goroutine.
	proc  *pen.Processor
	act   *activation
	idle  []chan error
	timer *time.Timer
}

type activation struct {
	cfg      Config
	want     uint32
	deadline time.Time
	done     chan activateResult
}

type activateResult struct {
	reset bool
	err   error
}

// NewEngine returns an engine that sends pen actions to sink and calls
// apply when a config becomes active.
func NewEngine(sink pen.Sink, apply func(Config)) *Engine {
	return &Engine{
		sink:            sink,
		apply:           apply,
		ActivateTimeout: ActivateTimeout,
		in:              make(chan protov2.Message, 256),
		cmd:             make(chan func()),
		quit:            make(chan struct{}),
		done:            make(chan struct{}),
	}
}

// Run processes input until Close. Call it once, on its own goroutine.
func (e *Engine) Run() {
	defer close(e.done)
	e.timer = time.NewTimer(time.Hour)
	e.timer.Stop()
	for {
		e.arm()
		select {
		case m := <-e.in:
			now := time.Now()
			if m.Header.MsgType == protov2.MsgTouch {
				e.touch(m)
				continue
			}
			if m.Header.MsgType == protov2.MsgInputReset && e.proc != nil && m.Header.SessionID == e.sid.Load() {
				e.touchReset()
			}
			if e.proc != nil {
				e.proc.Tick(now)
				e.proc.Handle(m, now)
				if e.NowMicros != nil && (m.Header.MsgType != protov2.MsgPenSamples || m.Header.ConfigID == e.proc.ConfigID()) {
					e.measure(&m, e.NowMicros())
				}
			}
			e.settle(now)
		case f := <-e.cmd:
			f()
		case <-e.timer.C:
			now := time.Now()
			if e.proc != nil {
				e.proc.Tick(now)
			}
			e.settle(now)
		case <-e.quit:
			e.endSession()
			return
		}
	}
}

// Close releases any pressed input and stops Run.
func (e *Engine) Close() {
	select {
	case <-e.quit:
	default:
		close(e.quit)
	}
	<-e.done
}

// Deliver queues one decoded input message. It blocks when the queue is
// full, which pushes back on the input TCP connection.
func (e *Engine) Deliver(m protov2.Message) {
	select {
	case e.in <- m:
	case <-e.quit:
	}
}

// SessionID returns the current session, 0 if none. Safe from any goroutine.
func (e *Engine) SessionID() uint32 { return e.sid.Load() }

// Start begins session sid, replacing (and releasing) any previous one.
// No input is injected until the first Activate: the processor starts
// with configId 0, which no tablet message carries.
func (e *Engine) Start(sid uint32) {
	e.call(func() {
		e.endSession()
		e.proc = pen.New(e.sink, sid, 0)
		e.sid.Store(sid)
	})
}

// End finishes session sid if it is still current, releasing input.
func (e *Engine) End(sid uint32) {
	e.call(func() {
		if e.proc != nil && e.sid.Load() == sid {
			e.endSession()
		}
	})
}

// ReleaseInput lets go of every pressed pen and finger input of session sid
// while the session goes on: the tablet has gone quiet and its up may never come.
func (e *Engine) ReleaseInput(sid uint32) {
	e.call(func() {
		if e.proc != nil && e.sid.Load() == sid {
			e.touchReset()
			e.proc.ReleaseAll()
		}
	})
}

// Activate implements 6.1 step 3: once every PenState up to lastStateSeq
// has been processed, cfg becomes active. If that takes longer than
// ActivateTimeout, all input is released first and reset is true.
func (e *Engine) Activate(ctx context.Context, sid uint32, cfg Config, lastStateSeq uint32) (reset bool, err error) {
	ch := make(chan activateResult, 1)
	ok := e.call(func() {
		if e.proc == nil || e.sid.Load() != sid {
			ch <- activateResult{err: ErrNoSession}
			return
		}
		if e.act != nil {
			e.act.done <- activateResult{err: errors.New("session: activation superseded")}
		}
		e.act = &activation{cfg: cfg, want: lastStateSeq, deadline: time.Now().Add(e.ActivateTimeout), done: ch}
		e.settle(time.Now())
	})
	if !ok {
		return false, ErrNoSession
	}
	select {
	case r := <-ch:
		return r.reset, r.err
	case <-ctx.Done():
		return false, ctx.Err()
	case <-e.quit:
		return false, ErrNoSession
	}
}

// WaitIdle returns once no stroke is down in session sid, so a configure
// may be sent (6.3).
func (e *Engine) WaitIdle(ctx context.Context, sid uint32) error {
	ch := make(chan error, 1)
	ok := e.call(func() {
		switch {
		case e.proc == nil || e.sid.Load() != sid:
			ch <- ErrNoSession
		case !e.proc.StrokeActive():
			ch <- nil
		default:
			e.idle = append(e.idle, ch)
		}
	})
	if !ok {
		return ErrNoSession
	}
	select {
	case err := <-ch:
		return err
	case <-ctx.Done():
		return ctx.Err()
	case <-e.quit:
		return ErrNoSession
	}
}

// call runs f on the engine goroutine and waits for it.
func (e *Engine) call(f func()) bool {
	done := make(chan struct{})
	select {
	case e.cmd <- func() { f(); close(done) }:
	case <-e.quit:
		return false
	}
	select {
	case <-done:
		return true
	case <-e.quit:
		return false
	}
}

// settle completes activation and idle waits that the last step allowed.
func (e *Engine) settle(now time.Time) {
	if e.proc == nil {
		return
	}
	if a := e.act; a != nil {
		switch {
		case e.proc.LastStateSeq() >= a.want:
			e.finishActivation(false)
		case !now.Before(a.deadline):
			e.proc.ReleaseAll()
			e.finishActivation(true)
		}
	}
	if len(e.idle) > 0 && !e.proc.StrokeActive() {
		for _, ch := range e.idle {
			ch <- nil
		}
		e.idle = nil
	}
}

func (e *Engine) finishActivation(reset bool) {
	a := e.act
	e.act = nil
	e.proc.SetConfig(a.cfg.ID)
	if e.apply != nil {
		e.apply(a.cfg)
	}
	a.done <- activateResult{reset: reset}
}

// TouchSink is implemented by a pen.Sink that also posts finger input (protocol 4.6).
type TouchSink interface {
	Touch(protov2.Touch)
	TouchReset()
}

// touch posts a finger step of the current session and config. A release (up, cancel,
// scroll end) applies even under another config so nothing stays pressed (like 4.5).
func (e *Engine) touch(m protov2.Message) {
	ts, ok := e.sink.(TouchSink)
	if !ok || e.proc == nil || m.Header.SessionID != e.sid.Load() {
		return
	}
	t := m.Touch
	release := t.Action == protov2.TouchLeftUp || t.Action == protov2.TouchCancel ||
		((t.Action == protov2.TouchScroll || t.Action == protov2.TouchMagnify || t.Action == protov2.TouchSwipe) &&
			t.Phase == protov2.ScrollEnded)
	if m.Header.ConfigID != e.proc.ConfigID() || e.proc.ConfigID() == 0 {
		if release {
			ts.TouchReset()
		}
		return
	}
	ts.Touch(t)
}

func (e *Engine) touchReset() {
	if ts, ok := e.sink.(TouchSink); ok {
		ts.TouchReset()
	}
}

func (e *Engine) endSession() {
	e.touchReset()
	if e.proc != nil {
		e.proc.ReleaseAll()
	}
	e.proc = nil
	e.sid.Store(0)
	if e.act != nil {
		e.act.done <- activateResult{err: ErrNoSession}
		e.act = nil
	}
	for _, ch := range e.idle {
		ch <- ErrNoSession
	}
	e.idle = nil
}

// arm sets the timer for the next pending-stroke or activation deadline.
func (e *Engine) arm() {
	e.timer.Stop()
	var next time.Time
	if e.proc != nil {
		if t, ok := e.proc.PendingDeadline(); ok {
			next = t
		}
	}
	if e.act != nil && (next.IsZero() || e.act.deadline.Before(next)) {
		next = e.act.deadline
	}
	if !next.IsZero() {
		e.timer.Reset(time.Until(next))
	}
}
