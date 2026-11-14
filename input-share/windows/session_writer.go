package main

import (
	"net"
	"sync"
	"time"
)

// Network backpressure can never block the input/ownership event loop.
type sessionWriter struct {
	conn  net.Conn
	lines *LineConn
	queue chan Message
	done  chan struct{}
	once  sync.Once
}

func newSessionWriter(c net.Conn, lines *LineConn) *sessionWriter {
	w := &sessionWriter{conn: c, lines: lines, queue: make(chan Message, 256), done: make(chan struct{})}
	go func() {
		for {
			select {
			case <-w.done:
				return
			case m := <-w.queue:
				_ = c.SetWriteDeadline(time.Now().Add(250 * time.Millisecond))
				if err := lines.Send(m); err != nil {
					w.close()
					return
				}
			}
		}
	}()
	return w
}
func (w *sessionWriter) send(m Message) bool {
	select {
	case <-w.done:
		return false
	default:
	}
	select {
	case w.queue <- m:
		return true
	default:
		w.close()
		return false
	}
}
func (w *sessionWriter) close() { w.once.Do(func() { close(w.done); _ = w.conn.Close() }) }
