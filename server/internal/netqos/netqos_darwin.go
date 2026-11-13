//go:build darwin

package netqos

import "syscall"

// soNetServiceType is SO_NET_SERVICE_TYPE from <sys/socket.h>.
const soNetServiceType = 0x1116

// Set sets SO_NET_SERVICE_TYPE to t on c and returns the value the kernel
// reports afterwards.
func Set(c syscall.Conn, t int) (int, error) {
	rc, err := c.SyscallConn()
	if err != nil {
		return 0, err
	}
	var got int
	var opErr error
	if err := rc.Control(func(fd uintptr) {
		if opErr = syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, soNetServiceType, t); opErr != nil {
			return
		}
		got, opErr = syscall.GetsockoptInt(int(fd), syscall.SOL_SOCKET, soNetServiceType)
	}); err != nil {
		return 0, err
	}
	return got, opErr
}
