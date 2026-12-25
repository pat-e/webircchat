//go:build !linux

package dcc

import "net"

func setRcvLowat(*net.TCPConn, int) error { return nil }
