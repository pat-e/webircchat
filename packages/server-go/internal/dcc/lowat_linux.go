package dcc

import (
	"net"
	"syscall"
)

// setRcvLowat sets how many bytes must arrive before the socket becomes
// readable. The end of the stream and errors still wake the reader at once.
func setRcvLowat(conn *net.TCPConn, n int) error {
	raw, err := conn.SyscallConn()
	if err != nil {
		return err
	}
	if cerr := raw.Control(func(fd uintptr) {
		err = syscall.SetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_RCVLOWAT, n)
	}); cerr != nil {
		return cerr
	}
	return err
}
