//go:build !darwin

package netqos

import (
	"errors"
	"syscall"
)

// Set is only implemented on macOS.
func Set(c syscall.Conn, t int) (int, error) {
	return 0, errors.New("netqos: unsupported on this OS")
}
