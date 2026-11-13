// Package netqos marks sockets with a macOS network service type, which sets
// the Wi-Fi access category (WMM) of what they send.
package netqos

import (
	"fmt"
	"syscall"
)

// Network service types (<sys/socket.h>). Apple asks for these instead of
// IP_TOS: the kernel maps them to the 802.11 user priority on Wi-Fi.
const (
	BE = 0 // best effort
	VI = 3 // interactive video
	VO = 4 // interactive voice
)

// Name returns a short label for a service type.
func Name(t int) string {
	switch t {
	case BE:
		return "BE"
	case VI:
		return "VI"
	case VO:
		return "VO"
	}
	return fmt.Sprintf("type %d", t)
}

// Describe sets service type t on c and returns a log fragment with the value
// read back, or the error. Failure leaves the socket usable at best effort.
func Describe(c syscall.Conn, t int) string {
	got, err := Set(c, t)
	if err != nil {
		return fmt.Sprintf("service type %s not set (%v)", Name(t), err)
	}
	return fmt.Sprintf("service type %s (read back %s)", Name(t), Name(got))
}
