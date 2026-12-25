package dcc

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"math"
	"net"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestRcvLowatThreshold(t *testing.T) {
	var calls []int
	var refuse error
	l := rcvLowat{current: 1, set: func(n int) error { calls = append(calls, n); return refuse }}
	for i, s := range []struct {
		fast bool
		left int64
		want int
	}{
		{false, math.MaxInt64, 1},
		{true, math.MaxInt64, fastLowat},
		{true, spliceChunk + fastLowat, fastLowat},
		{true, spliceChunk + fastLowat - 1, 1},
		{true, 2 * spliceChunk, fastLowat},
		{false, 2 * spliceChunk, 1},
		{true, spliceChunk, 1},
		{true, 1, 1},
	} {
		l.fast = s.fast
		l.before(s.left)
		if l.current != s.want {
			t.Errorf("step %d: got %d, want %d", i, l.current, s.want)
		}
	}
	if len(calls) != 4 {
		t.Error("unchanged values must not be set again:", calls)
	}
	refuse = errors.New("refused")
	l.fast = true
	l.before(math.MaxInt64)
	if l.current != 1 {
		t.Error("a refused value must not count as set")
	}
}

// The value of the socket after a read is the one that the read used.
func TestSpliceLowat(t *testing.T) {
	listener, err := net.ListenTCP("tcp", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	check(t, err)
	defer listener.Close()
	peer, err := net.Dial("tcp", listener.Addr().String())
	check(t, err)
	defer peer.Close()
	conn, err := listener.AcceptTCP()
	check(t, err)
	defer conn.Close()
	file, err := os.Create(filepath.Join(t.TempDir(), "f"))
	check(t, err)
	defer file.Close()

	move := spliced(file, conn)
	step := func(name string, send, limit int64, wait time.Duration, want int, wantErr error) {
		t.Helper()
		sent := make(chan error, 1)
		go func() { _, err := peer.Write(make([]byte, send)); sent <- err }()
		check(t, conn.SetReadDeadline(time.Now().Add(wait)))
		if n, err := move(limit); n != send || !errors.Is(err, wantErr) {
			t.Fatal(name, n, err)
		}
		check(t, <-sent)
		raw, err := conn.SyscallConn()
		check(t, err)
		var got int
		check(t, raw.Control(func(fd uintptr) { got, err = syscall.GetsockoptInt(int(fd), syscall.SOL_SOCKET, syscall.SO_RCVLOWAT) }))
		check(t, err)
		if max(got, 1) != want { // The kernel reports 0 until the first call.
			t.Errorf("%s: SO_RCVLOWAT is %d, want %d", name, got, want)
		}
	}
	const long, short = 10 * time.Second, 100 * time.Millisecond
	step("first chunk", spliceChunk, math.MaxInt64, long, 1, nil)
	step("fast", spliceChunk, math.MaxInt64, long, fastLowat, nil)
	step("speed drops", fastLowat, math.MaxInt64, short, fastLowat, os.ErrDeadlineExceeded)
	step("slow", 1000, math.MaxInt64, short, 1, os.ErrDeadlineExceeded)
	step("fast again", spliceChunk, math.MaxInt64, long, 1, nil)
	step("fast again", spliceChunk, 3*spliceChunk, long, fastLowat, nil)
	step("end of the file", spliceChunk, spliceChunk, long, 1, nil)

	// A closed socket cannot take the option, and the read reports that itself.
	conn.Close()
	if setRcvLowat(conn, 1) == nil {
		t.Error("a closed socket must be refused")
	}
}

// A sender that stops after a fast start leaves less than fastLowat bytes in the
// socket. They must reach the file and be acknowledged without more data.
func TestSpliceSpeedDrop(t *testing.T) {
	f := setup(t)
	data := bytes.Repeat([]byte("0123456789abcdef!"), (3*spliceChunk)/17)
	f.req.Offer.TotalBytes = size(int64(len(data)))
	accept := f.serve(nil)
	f.start()
	peer := accept()
	const pause = 2*spliceChunk + 1000
	go peer.Write(data[:pause])
	check(t, peer.SetReadDeadline(time.Now().Add(2*time.Second)))
	for ack := make([]byte, 4); binary.BigEndian.Uint32(ack) != pause; {
		_, err := io.ReadFull(peer, ack)
		check(t, err)
	}
	go io.Copy(io.Discard, peer)
	_, err := peer.Write(data[pause:])
	check(t, err)
	r, err := f.wait()
	check(t, err)
	f.same(r.Path, data)
}
