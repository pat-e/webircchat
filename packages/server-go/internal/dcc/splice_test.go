//go:build linux

package dcc

import (
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"
)

// readBytes returns how much the process has read through read(2). Spliced data
// is not included.
func readBytes(t testing.TB) int64 {
	t.Helper()
	data, err := os.ReadFile("/proc/self/io")
	if err != nil {
		t.Skip(err)
	}
	var n int64
	_, err = fmt.Sscanf(string(data), "rchar: %d", &n)
	check(t, err)
	return n
}

// run downloads total bytes from a fast local sender.
func run(t testing.TB, total int64, offset int64, limit float64) time.Duration {
	f := setup(t)
	f.req.Settings.SpeedLimitKBps = limit
	f.req.Offer.TotalBytes = size(total)
	f.req.Keep = true
	accept := f.serve(nil)
	if offset > 0 {
		f.partial(make([]byte, offset))
	}
	start := time.Now()
	f.start()
	if offset > 0 {
		o, _, err := ParseDcc("n", "Bot", strings.Replace(f.line(), "RESUME", "ACCEPT", 1))
		check(t, err)
		f.Accept(o)
	}
	peer := accept()
	go io.Copy(io.Discard, peer)
	block := make([]byte, 1<<20)
	for left := total - offset; left > 0; left -= int64(len(block)) {
		_, err := peer.Write(block[:min(left, int64(len(block)))])
		check(t, err)
	}
	_, err := f.wait()
	check(t, err)
	return time.Since(start)
}

// This counts for the whole process, so it must not run in parallel.
func TestSpliceIsUsed(t *testing.T) {
	const total, offset = 64 << 20, 1 << 20
	for _, tc := range []struct {
		name          string
		offset, limit int64
		spliced       bool
	}{{"new", 0, 0, true}, {"resumed", offset, 0, true}, {"limited", 0, 1 << 30, false}} {
		before := readBytes(t)
		run(t, total, tc.offset, float64(tc.limit))
		n := readBytes(t) - before
		t.Logf("%s: %d of %d bytes passed through user space", tc.name, n, total)
		if spliced := n < total/10; spliced != tc.spliced {
			t.Errorf("%s: read %d bytes", tc.name, n)
		}
	}
}

// A file system without splice support switches later downloads to the buffer.
func TestSpliceFallback(t *testing.T) {
	f := setup(t)
	f.noSplice.Store(true)
	f.req.Offer.TotalBytes = size(3)
	accept := f.serve(nil)
	f.start()
	accept().Write([]byte("abc"))
	r, err := f.wait()
	check(t, err)
	f.same(r.Path, []byte("abc"))
}

const benchBytes = 1 << 30

// TestMain doubles as the benchmark's sender, so that the measured process only
// receives.
func TestMain(m *testing.M) {
	if os.Getenv("DCC_BENCH_SENDER") == "" {
		os.Exit(m.Run())
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		panic(err)
	}
	fmt.Println(l.Addr().(*net.TCPAddr).Port)
	block := make([]byte, 1<<20)
	for {
		conn, err := l.Accept()
		if err != nil {
			panic(err)
		}
		go io.Copy(io.Discard, conn)
		for range benchBytes / len(block) {
			if _, err = conn.Write(block); err != nil {
				break
			}
		}
	}
}

func BenchmarkReceive(b *testing.B) {
	cmd := exec.Command(os.Args[0])
	cmd.Env = append(os.Environ(), "DCC_BENCH_SENDER=1")
	out, err := cmd.StdoutPipe()
	check(b, err)
	check(b, cmd.Start())
	b.Cleanup(func() { cmd.Process.Kill(); cmd.Wait() })
	var port int
	_, err = fmt.Fscan(out, &port)
	check(b, err)
	cpu := func() time.Duration {
		var u syscall.Rusage
		check(b, syscall.Getrusage(syscall.RUSAGE_SELF, &u))
		return time.Duration(u.Utime.Nano() + u.Stime.Nano())
	}
	for _, mode := range []string{"splice", "buffered"} {
		b.Run(mode, func(b *testing.B) {
			b.SetBytes(benchBytes)
			var used time.Duration
			for b.Loop() {
				f := setup(b)
				f.noSplice.Store(mode == "buffered")
				f.req.Offer.Port = port
				f.req.Offer.TotalBytes = size(benchBytes)
				f.req.Keep = true
				before := cpu()
				f.start()
				r, err := f.wait()
				used += cpu() - before
				check(b, err)
				b.StopTimer() // Freeing the page cache is not part of the transfer.
				check(b, os.Remove(r.Path))
				b.StartTimer()
			}
			b.ReportMetric(float64(used.Milliseconds())/float64(b.N), "cpu-ms/GiB")
		})
	}
}
