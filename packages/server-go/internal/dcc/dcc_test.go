package dcc

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	mathrand "math/rand/v2"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"webircchat/internal/models"
)

func check(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func size(n int64) *int64 { return &n }

type outcome struct {
	Result
	err error
}

// fixture is one download. The test plays the bot.
type fixture struct {
	testing.TB
	*Manager
	req    Request
	lines  chan string // sent to the bot
	done   chan outcome
	cancel context.CancelFunc

	mu       sync.Mutex
	transfer models.Transfer
	seen     []models.Transfer
}

func setup(t testing.TB) *fixture {
	root := t.TempDir()
	f := &fixture{TB: t, Manager: New(filepath.Join(root, "downloads"), filepath.Join(root, "incomplete")),
		lines: make(chan string, 8), done: make(chan outcome, 1)}
	f.req = Request{
		Offer: Offer{NetworkID: "n", Bot: "Bot", Filename: "a file.bin", IP: "127.0.0.1"},
		Settings: models.Settings{SettingsFields: models.SettingsFields{RequestTimeoutSec: 5, PassiveDccEnabled: true,
			PublicIP: "127.0.0.1", PassivePortMin: 1, PassivePortMax: 1}},
		Send: func(line string) error { f.lines <- line; return nil },
		Progress: func(change func(*models.Transfer)) {
			f.mu.Lock()
			defer f.mu.Unlock()
			change(&f.transfer)
			f.seen = append(f.seen, f.transfer)
		},
	}
	return f
}

func (f *fixture) partial(data []byte) string {
	f.Helper()
	check(f, os.MkdirAll(f.IncompleteDir, 0755))
	path := filepath.Join(f.IncompleteDir, f.req.Offer.Filename)
	if data != nil {
		check(f, os.WriteFile(path, data, 0644))
	}
	return path
}

func (f *fixture) start() {
	ctx, cancel := context.WithCancel(context.Background())
	f.cancel = cancel
	f.Cleanup(cancel)
	go func() {
		r, err := f.Receive(ctx, f.req)
		f.done <- outcome{r, err}
	}()
}

func (f *fixture) wait() (Result, error) {
	f.Helper()
	select {
	case o := <-f.done:
		return o.Result, o.err
	case <-time.After(20 * time.Second):
		f.Fatal("transfer did not finish")
		return Result{}, nil
	}
}

func (f *fixture) status() models.Transfer {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.transfer
}

// received returns the transfer as it was before the finished file was moved.
func (f *fixture) received() models.Transfer {
	f.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	n := len(f.seen)
	if n < 2 || f.seen[n-1].StatusMessage != Moving {
		f.Fatalf("not moved last: %+v", f.seen)
	}
	return f.seen[n-2]
}

func (f *fixture) line() string {
	f.Helper()
	select {
	case line := <-f.lines:
		return line
	case <-time.After(5 * time.Second):
		f.Fatal("no message to the bot")
		return ""
	}
}

// serve opens the bot's port and returns a function that accepts the client.
func (f *fixture) serve(config *tls.Config) (accept func() net.Conn) {
	f.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	check(f, err)
	f.Cleanup(func() { l.Close() })
	f.req.Offer.Port = l.Addr().(*net.TCPAddr).Port
	f.req.Offer.SSL = config != nil
	return func() net.Conn {
		f.Helper()
		check(f, l.(*net.TCPListener).SetDeadline(time.Now().Add(5*time.Second)))
		conn, err := l.Accept()
		check(f, err)
		if config != nil {
			conn = tls.Server(conn, config)
		}
		f.Cleanup(func() { conn.Close() })
		return conn
	}
}

func certificate() *tls.Config {
	s := httptest.NewTLSServer(nil)
	defer s.Close()
	return &tls.Config{Certificates: s.TLS.Certificates}
}

func readAck(t testing.TB, conn net.Conn, width int) uint64 {
	t.Helper()
	check(t, conn.SetReadDeadline(time.Now().Add(5*time.Second)))
	buf := make([]byte, width)
	_, err := io.ReadFull(conn, buf)
	check(t, err)
	if width == 8 {
		return binary.BigEndian.Uint64(buf)
	}
	return uint64(binary.BigEndian.Uint32(buf))
}

// acks reads until the client closes and returns the whole ACK stream.
func acks(t testing.TB, conn net.Conn) <-chan []byte {
	out := make(chan []byte, 1)
	go func() {
		conn.SetReadDeadline(time.Now().Add(20 * time.Second))
		data, err := io.ReadAll(conn)
		if err != nil {
			t.Error("ACK stream must end cleanly:", err)
		}
		out <- data
	}()
	return out
}

func checkAcks(t testing.TB, stream []byte, total uint64) {
	t.Helper()
	if len(stream) == 0 || len(stream)%4 != 0 {
		t.Fatal("bad ACK stream length", len(stream))
	}
	var last uint64
	for i := 0; i < len(stream); i += 4 {
		n := uint64(binary.BigEndian.Uint32(stream[i:]))
		if i > 0 && n <= last {
			t.Fatal("ACKs must increase", last, n)
		}
		last = n
	}
	if last != total {
		t.Fatal("final ACK", last, "want", total)
	}
}

func (f *fixture) same(path string, want []byte) {
	f.Helper()
	got, err := os.ReadFile(path)
	check(f, err)
	if !bytes.Equal(got, want) {
		f.Fatalf("%s differs: %d bytes, want %d", path, len(got), len(want))
	}
}

func random(n int) []byte {
	data := make([]byte, n)
	rand.Read(data)
	return data
}

func TestSanitizeFilename(t *testing.T) {
	for name, want := range map[string]string{
		"a.txt": "a.txt", "../../etc/passwd": "passwd", `C:\dir\x.bin`: "x.bin", " a\x01b<c>:|?*\" ": "abc", "dir/": "dir",
		"": "", "..": "", ".": "", "/": "", "a/..": "", "???": "",
		"a.txt.": "a.txt", "a.b...": "a.b", "a. . ": "a", ".hidden.": ".hidden", "...": "", " .. . ": "", "a/...": "", "?.": "", "x/y./": "y", strings.Repeat("x", 230): strings.Repeat("x", 230), strings.Repeat("ü", 116): "",
	} {
		got, err := SanitizeFilename(name)
		if got != want || (err != nil) != (want == "") {
			t.Errorf("%q: %q %v", name, got, err)
		}
	}
}

func TestParseDcc(t *testing.T) {
	show := func(text string) string {
		o, accept, err := ParseDcc("n", "Bot", text)
		if err != nil {
			return "error"
		}
		total := int64(-1)
		if o.TotalBytes != nil {
			total = *o.TotalBytes
		}
		return fmt.Sprintf("%s|%s|%d|%d|%s|%v|%v", o.Filename, o.IP, o.Port, total, o.Token, o.SSL, accept)
	}
	for text, want := range map[string]string{
		"DCC SEND a.txt 2130706433 5000 42":                    "a.txt|127.0.0.1|5000|42||false|false",
		"\x01dcc send \"a b.txt\" 192.168.1.2 5000\x01":        "a b.txt|192.168.1.2|5000|-1||false|false",
		"SSEND movie.mkv 4294967295 1 9007199254740991":        "movie.mkv|255.255.255.255|1|9007199254740991||true|false",
		"DCC SEND x 2001:db8::1 5000 1":                        "x|2001:db8::1|5000|1||false|false",
		`DCC SEND "..\..\x" 1 0 7 tok`:                         "x|0.0.0.1|0|7|tok|false|false",
		"DCC ACCEPT x 5000 100":                                "x||5000|100||false|true",
		`DCC ACCEPT "x y" 0 100 77`:                            "x y||0|100|77|false|true",
		"DCC SEND x 1 0 7":                                     "error",
		"DCC SEND x 4294967296 5000 7":                         "error",
		"DCC SEND x 1.2.3 5000 7":                              "error",
		"DCC SEND x 1 65536 7":                                 "error",
		"DCC SEND x 1 -1 7 t":                                  "error",
		"DCC SEND x 1 5000 -7":                                 "error",
		"DCC SEND x 1 5000 9007199254740992":                   "error",
		"DCC SEND x 1 5000 7 t extra":                          "error",
		"DCC SEND x 1":                                         "error",
		"DCC SEND .. 1 5000 7":                                 "error",
		"DCC CHAT chat 1 5000":                                 "error",
		"DCC RESUME x 5000 7":                                  "error",
		"DCC SEND my file.txt 2130706433 5000 42":              "error",
		"DCC SEND " + strings.Repeat("x", 300) + " 1 5000 100": "error",
	} {
		if got := show(text); got != want {
			t.Errorf("%q\n got %s\nwant %s", text, got, want)
		}
	}
}

func TestMakeAck(t *testing.T) {
	const gib4 = 1 << 32
	for _, tc := range []struct {
		total    *int64
		received int64
		want     string
	}{
		{size(10), 10, "0000000a"}, {nil, 7, "00000007"}, {size(gib4 - 1), gib4 - 1, "ffffffff"}, {nil, gib4 + 5, "00000005"},
		{size(gib4), 5, "0000000000000005"}, {size(gib4 + 3), gib4 + 3, "0000000100000003"},
	} {
		if got := fmt.Sprintf("%x", makeAck(tc.total, tc.received)); got != tc.want {
			t.Error(got, tc.want)
		}
	}
}

func TestActive(t *testing.T) {
	payload := random(12<<20 + 457)
	for name, config := range map[string]*tls.Config{"plain": nil, "tls": certificate(), "tls12 rsa": {
		MaxVersion: tls.VersionTLS12, CipherSuites: []uint16{tls.TLS_RSA_WITH_AES_256_CBC_SHA}, Certificates: certificate().Certificates}} {
		t.Run(name, func(t *testing.T) {
			f := setup(t)
			f.req.Offer.TotalBytes = size(int64(len(payload)))
			accept := f.serve(config)
			f.start()
			peer := accept()
			// An immediate TLS close_notify would drop the ACKs, so only read.
			stream := acks(t, peer)
			for rest := payload; len(rest) > 0; {
				n, err := peer.Write(rest[:min(len(rest), 37<<10+3)])
				check(t, err)
				rest = rest[n:]
			}
			r, err := f.wait()
			check(t, err)
			if r.Path != filepath.Join(f.DownloadDir, "a file.bin") || r.Bytes != int64(len(payload)) {
				t.Fatal(r)
			}
			f.same(r.Path, payload)
			checkAcks(t, <-stream, uint64(len(payload)))
			mode := map[bool]string{true: "active_ssl", false: "active"}[config != nil]
			if v := f.received(); v.ReceivedBytes != r.Bytes || *v.Mode != mode || *v.ETASeconds != 0 || v.SpeedBps <= 0 {
				t.Fatalf("%+v", v)
			}
			if _, err = os.Stat(f.partial(nil)); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("partial file remains")
			}
		})
	}
}

func TestUnknownAndZeroSize(t *testing.T) {
	for _, total := range []*int64{nil, size(0)} {
		f := setup(t)
		f.req.Offer.TotalBytes = total
		accept := f.serve(nil)
		f.start()
		peer := accept()
		want := []byte{}
		if total == nil {
			want = random(300_000)
			go func() {
				peer.Write(want)
				peer.(*net.TCPConn).CloseWrite()
			}()
		}
		r, err := f.wait()
		check(t, err)
		f.same(r.Path, want)
		data, err := io.ReadAll(peer)
		check(t, err)
		checkAcks(t, data, uint64(len(want)))
	}
}

// A strict sender waits for the ACK of each block.
func TestLockstepSender(t *testing.T) {
	t.Parallel()
	f := setup(t)
	payload := random(5 * 2048)
	f.req.Offer.TotalBytes = size(int64(len(payload)))
	accept := f.serve(nil)
	f.start()
	peer := accept()
	for sent := 0; sent < len(payload); {
		_, err := peer.Write(payload[sent : sent+2048])
		check(t, err)
		if sent += 2048; readAck(t, peer, 4) != uint64(sent) {
			t.Fatal("wrong ACK after", sent)
		}
	}
	r, err := f.wait()
	check(t, err)
	f.same(r.Path, payload)
}

func TestSenderIgnoresAcks(t *testing.T) {
	f := setup(t)
	payload := random(8 << 20)
	f.req.Offer.TotalBytes = size(int64(len(payload)))
	accept := f.serve(nil)
	f.start()
	peer := accept()
	check(t, peer.(*net.TCPConn).SetReadBuffer(1))
	_, err := peer.Write(payload)
	check(t, err)
	r, err := f.wait()
	check(t, err)
	f.same(r.Path, payload)
}

// Blocked ACK writes must not stop the receiver or the end of the transfer.
func TestBlockedAcks(t *testing.T) {
	t.Parallel()
	client, server := net.Pipe() // Writes block until somebody reads.
	defer client.Close()
	defer server.Close()
	total := int64(3)
	a := newAcker(client, &total)
	for a.send(1) {
	}
	start := time.Now()
	a.finish(3)
	if d := time.Since(start); d > 3*finalAckWait {
		t.Fatal(d)
	}
}

func TestRejectsBadSizes(t *testing.T) {
	for name, tc := range map[string]struct {
		total int64
		send  string
		tls   bool
		want  string
	}{
		"oversized":     {2, "abc", false, "DCC size exceeded"},
		"oversized tls": {2, "abc", true, "DCC size exceeded"},
		"short":         {10, "abc", false, "Incomplete DCC transfer"},
		"short tls":     {10, "abc", true, "Incomplete DCC transfer"},
	} {
		t.Run(name, func(t *testing.T) {
			f := setup(t)
			f.req.Offer.TotalBytes = &tc.total
			var config *tls.Config
			if tc.tls {
				config = certificate()
			}
			accept := f.serve(config)
			f.start()
			peer := accept()
			go func() {
				peer.Write([]byte(tc.send))
				if strings.HasPrefix(name, "short") {
					peer.(interface{ CloseWrite() error }).CloseWrite()
				}
			}()
			if _, err := f.wait(); err == nil || err.Error() != tc.want {
				t.Fatal(err)
			}
			f.same(f.partial(nil), []byte("abc")[:min(3, tc.total)])
			if entries, _ := os.ReadDir(f.DownloadDir); len(entries) != 0 {
				t.Fatal("published", entries)
			}
		})
	}
}

func TestResume(t *testing.T) {
	payload := random(3 << 20)
	const offset = 1<<20 + 11
	for _, passive := range []bool{false, true} {
		for _, limit := range []float64{0, 1 << 20} { // Spliced and buffered.
			t.Run(fmt.Sprintf("passive=%v limit=%v", passive, limit), func(t *testing.T) {
				f := setup(t)
				f.req.Settings.SpeedLimitKBps = limit
				f.req.Offer.TotalBytes = size(int64(len(payload)))
				f.partial(payload[:offset])
				var accept func() net.Conn
				if passive {
					f.req.Offer.Token = "777"
					f.req.Settings.PassivePortMin = freePort(t)
					f.req.Settings.PassivePortMax = f.req.Settings.PassivePortMin
				} else {
					accept = f.serve(nil)
				}
				f.start()
				line := f.line()
				want := fmt.Sprintf(`DCC RESUME "a file.bin" %d %d`, f.req.Offer.Port, offset)
				if passive {
					want += " 777"
				}
				if line != want {
					t.Fatalf("%q want %q", line, want)
				}
				// Answers for other transfers must not start this one.
				for _, other := range []string{
					strings.Replace(line, "a file", "b file", 1), strings.Replace(line, "10485", "10484", 1), line + "8",
				} {
					o, accept, err := ParseDcc("n", "Bot", strings.Replace(other, "RESUME", "ACCEPT", 1))
					if err == nil && accept {
						f.Accept(o)
					}
				}
				select {
				case o := <-f.done:
					t.Fatal(o)
				case line := <-f.lines:
					t.Fatal(line)
				case <-time.After(50 * time.Millisecond):
				}
				o, accepted, err := ParseDcc("n", "bOT", strings.Replace(line, "RESUME", "ACCEPT", 1))
				check(t, err)
				if !accepted {
					t.Fatal(o)
				}
				f.Accept(o)
				f.Accept(o) // Duplicates are harmless.
				var peer net.Conn
				if passive {
					peer = dial(t, f.line(), fmt.Sprintf(`DCC SEND "a file.bin" 2130706433 %d %d 777`, f.req.Settings.PassivePortMin, len(payload)))
				} else {
					peer = accept()
				}
				stream := acks(t, peer)
				_, err = peer.Write(payload[offset:])
				check(t, err)
				r, err := f.wait()
				check(t, err)
				if r.Bytes != int64(len(payload)) {
					t.Fatal(r)
				}
				f.same(r.Path, payload)
				checkAcks(t, <-stream, uint64(len(payload)))
				if f.seen[0].ReceivedBytes != offset {
					t.Fatal(f.seen[0])
				}
			})
		}
	}
}

func TestResumeEdges(t *testing.T) {
	t.Parallel()
	// No answer.
	f := setup(t)
	f.req.Settings.RequestTimeoutSec = 1
	f.req.Offer.TotalBytes = size(10)
	f.serve(nil)
	path := f.partial([]byte("abc"))
	f.start()
	f.line()
	if _, err := f.wait(); err == nil || err.Error() != "DCC RESUME aborted or timed out" {
		t.Fatal(err)
	}
	f.same(path, []byte("abc"))

	// A partial file as large as the offer starts over.
	f = setup(t)
	f.req.Offer.TotalBytes = size(3)
	f.partial([]byte("oldest"))
	accept := f.serve(nil)
	f.start()
	accept().Write([]byte("new"))
	r, err := f.wait()
	check(t, err)
	f.same(r.Path, []byte("new"))
	if len(f.lines) != 0 {
		t.Fatal("asked to resume")
	}

	// Links are never followed.
	f = setup(t)
	f.req.Offer.TotalBytes = size(3)
	f.partial(nil)
	check(t, os.Symlink("/etc/passwd", f.partial(nil)))
	f.serve(nil)
	f.start()
	if _, err = f.wait(); err == nil || err.Error() != "Invalid partial file" {
		t.Fatal(err)
	}
}

// Sparse files make a 64-bit resume cheap.
func TestLargeFileAck(t *testing.T) {
	const offset = 1 << 32
	f := setup(t)
	f.req.Offer.TotalBytes = size(offset + 3)
	f.req.Keep = true
	path := f.partial([]byte{})
	check(t, os.Truncate(path, offset))
	accept := f.serve(nil)
	f.start()
	o, _, err := ParseDcc("n", "Bot", strings.Replace(f.line(), "RESUME", "ACCEPT", 1))
	check(t, err)
	f.Accept(o)
	peer := accept()
	_, err = peer.Write([]byte("abc"))
	check(t, err)
	if got := readAck(t, peer, 8); got != offset+3 {
		t.Fatal(got)
	}
	r, err := f.wait()
	check(t, err)
	info, err := os.Stat(path)
	check(t, err)
	if info.Size() != offset+3 || r.Path != path {
		t.Fatal(r, info.Size())
	}
}

// freePort returns the first of two free ports. It stays below the range the
// system picks from, so other tests cannot take them in the meantime.
func freePort(t testing.TB) int {
	t.Helper()
	for range 50 {
		port := 20000 + mathrand.IntN(12000)
		l, err := net.Listen("tcp4", fmt.Sprintf("0.0.0.0:%d", port))
		if err != nil {
			continue
		}
		next, err := net.Listen("tcp4", fmt.Sprintf("0.0.0.0:%d", port+1))
		l.Close()
		if err == nil {
			next.Close()
			return port
		}
	}
	t.Fatal("no free ports")
	return 0
}

func dial(t testing.TB, line, want string) net.Conn {
	t.Helper()
	if line != want {
		t.Fatalf("got %q want %q", line, want)
	}
	o, _, err := ParseDcc("n", "me", line)
	check(t, err)
	conn, err := net.Dial("tcp", net.JoinHostPort(o.IP, strconv.Itoa(o.Port)))
	check(t, err)
	t.Cleanup(func() { conn.Close() })
	return conn
}

func TestPassive(t *testing.T) {
	f := setup(t)
	payload := random(5 << 20)
	port := freePort(t)
	busy, err := net.Listen("tcp4", fmt.Sprintf("0.0.0.0:%d", port))
	check(t, err)
	defer busy.Close()
	f.req.Offer.Token, f.req.Offer.TotalBytes = "42", size(int64(len(payload)))
	f.req.Settings.PublicIP = "203.0.113.9" // Overrides detection.
	f.lookupURL = "http://127.0.0.1:1"
	f.req.Settings.PassivePortMin, f.req.Settings.PassivePortMax = port, port
	f.start()
	if _, err = f.wait(); err == nil || err.Error() != "No passive port available" {
		t.Fatal(err)
	}
	f.req.Settings.PassivePortMax = port + 1
	f.start()
	line := f.line()
	if got := f.status().StatusMessage; got != "Waiting for bot to connect (passive DCC)…" {
		t.Fatal(got)
	}
	if want := fmt.Sprintf(`DCC SEND "a file.bin" 3405803785 %d %d 42`, port+1, len(payload)); line != want {
		t.Fatalf("%q want %q", line, want)
	}
	peer, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", port+1))
	check(t, err)
	defer peer.Close()
	stream := acks(t, peer)
	_, err = peer.Write(payload)
	check(t, err)
	r, err := f.wait()
	check(t, err)
	f.same(r.Path, payload)
	checkAcks(t, <-stream, uint64(len(payload)))
	if *f.status().Mode != "passive" {
		t.Fatal(f.status())
	}
}

func TestPassiveRejected(t *testing.T) {
	t.Parallel()
	for want, change := range map[string]func(*Request){
		"Passive DCC disabled":                             func(r *Request) { r.Settings.PassiveDccEnabled = false },
		"Passive SSL DCC (reverse SSEND) is not supported": func(r *Request) { r.Offer.SSL = true },
		"Bot did not connect for passive DCC":              func(r *Request) { r.Settings.RequestTimeoutSec = 1 },
		"Set DCC_PUBLIC_IP to an IPv4 address":             func(r *Request) { r.Settings.PublicIP = "::1" },
		"Invalid filename":                                 func(r *Request) { r.Offer.Filename = ".." },
		"IRC is gone":                                      func(r *Request) { r.Send = func(string) error { return errors.New("IRC is gone") } },
	} {
		f := setup(t)
		f.req.Offer.Token = "1"
		f.req.Settings.PassivePortMin = freePort(t)
		f.req.Settings.PassivePortMax = f.req.Settings.PassivePortMin
		change(&f.req)
		f.start()
		if _, err := f.wait(); err == nil || err.Error() != want {
			t.Errorf("%v want %s", err, want)
		}
	}
}

func TestPublicIPLookup(t *testing.T) {
	answer, calls := "not an address", 0
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		io.WriteString(w, answer)
	}))
	defer s.Close()
	m := New("", "")
	m.lookupURL = s.URL
	if _, err := m.address(t.Context(), ""); err == nil {
		t.Fatal("accepted garbage")
	}
	answer = "198.51.100.7\n"
	for range 2 {
		ip, err := m.address(t.Context(), "")
		check(t, err)
		if ip != 198<<24|51<<16|100<<8|7 {
			t.Fatal(ip)
		}
	}
	if calls != 2 {
		t.Fatal("must cache only a valid address", calls)
	}
	s.Close()
	m = New("", "")
	m.lookupURL = s.URL
	if _, err := m.address(t.Context(), ""); err == nil || err.Error() != "Cannot detect public IP" {
		t.Fatal(err)
	}
}

func TestSpeedLimit(t *testing.T) {
	t.Parallel()
	for _, config := range []*tls.Config{nil, certificate()} {
		f := setup(t)
		payload := random(1 << 20)
		f.req.Settings.SpeedLimitKBps = 1024 // One second.
		f.req.Offer.TotalBytes = size(int64(len(payload)))
		accept := f.serve(config)
		start := time.Now()
		f.start()
		go accept().Write(payload)
		r, err := f.wait()
		check(t, err)
		if d := time.Since(start); d < 950*time.Millisecond || d > 2500*time.Millisecond {
			t.Fatal("took", d)
		}
		f.same(r.Path, payload)
		f.mu.Lock()
		for _, v := range f.seen {
			if v.SpeedBps > 1.5*(1<<20) {
				t.Error("reported", v.SpeedBps)
			}
		}
		f.mu.Unlock()
	}
}

func TestCancel(t *testing.T) {
	stages := map[string]func(f *fixture){
		"splice": func(f *fixture) {
			accept := f.serve(nil)
			f.start()
			peer := accept()
			peer.Write([]byte("abc"))
			readAck(f, peer, 4)
		},
		"tls": func(f *fixture) {
			accept := f.serve(certificate())
			f.start()
			peer := accept()
			peer.Write([]byte("abc"))
			readAck(f, peer, 4)
		},
		"throttled": func(f *fixture) {
			f.req.Settings.SpeedLimitKBps = 0.001
			f.req.Offer.TotalBytes = size(3)
			accept := f.serve(nil)
			f.start()
			accept().Write([]byte("abc"))
			for f.status().ReceivedBytes != 3 {
				time.Sleep(time.Millisecond)
			}
		},
		"resume": func(f *fixture) {
			f.partial([]byte("abc"))
			f.serve(nil)
			f.start()
			f.line()
		},
		"passive": func(f *fixture) {
			f.partial([]byte("abc"))
			f.req.Offer.Token = "1"
			f.req.Settings.PassivePortMin = freePort(f)
			f.req.Settings.PassivePortMax = f.req.Settings.PassivePortMin
			f.start()
			o, _, err := ParseDcc("n", "Bot", strings.Replace(f.line(), "RESUME", "ACCEPT", 1))
			check(f, err)
			f.Accept(o)
			f.line()
		},
	}
	for name, stage := range stages {
		t.Run(name, func(t *testing.T) {
			f := setup(t)
			f.req.Settings.RequestTimeoutSec = 60
			f.req.Offer.TotalBytes = size(42)
			stage(f)
			start := time.Now()
			f.cancel()
			if _, err := f.wait(); !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
			if d := time.Since(start); d > time.Second {
				t.Fatal("took", d)
			}
			f.same(f.partial(nil), []byte("abc"))
			if entries, _ := os.ReadDir(f.DownloadDir); len(entries) != 0 {
				t.Fatal("published", entries)
			}
		})
	}
}

// Cancelling while data is pouring in must count exactly what is in the file.
func TestCancelBusy(t *testing.T) {
	f := setup(t)
	payload := random(1 << 20)
	f.req.Offer.TotalBytes = size(1 << 40)
	accept := f.serve(nil)
	f.start()
	peer := accept()
	go io.Copy(io.Discard, peer)
	go func() {
		for {
			if _, err := peer.Write(payload); err != nil {
				return
			}
		}
	}()
	for f.status().ReceivedBytes == 0 {
		time.Sleep(time.Millisecond)
	}
	f.cancel()
	if _, err := f.wait(); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	file, err := os.Open(f.partial(nil))
	check(t, err)
	defer file.Close()
	info, err := file.Stat()
	check(t, err)
	if info.Size() < f.status().ReceivedBytes {
		t.Fatal(info.Size(), f.status().ReceivedBytes)
	}
	tail := make([]byte, 4096)
	at := info.Size() - info.Size()%4096 - 4096
	_, err = file.ReadAt(tail, at)
	check(t, err)
	if !bytes.Equal(tail, payload[at%(1<<20):][:4096]) {
		t.Fatal("corrupt tail")
	}
}

func TestSpeedometer(t *testing.T) {
	const mb = 1_000_000
	const offset = 700 * mb // A resumed file must not count as speed.
	for name, tc := range map[string]struct{ rates, want []int64 }{
		"steady": {[]int64{480, 480, 480, 480, 480, 480, 480}, []int64{480, 480, 480, 480, 480, 480, 480}},
		"dip":    {[]int64{480, 480, 480, 480, 480, 120, 480, 480, 480, 480, 480}, []int64{480, 480, 480, 480, 480, 408, 408, 408, 408, 408, 480}},
		// The first reports average what there is instead of climbing from zero.
		"ramp in": {[]int64{100, 200, 300, 400, 500, 600}, []int64{100, 150, 200, 250, 300, 400}},
		"drop":    {[]int64{400, 400, 400, 400, 400, 100, 100, 100, 100, 100}, []int64{400, 400, 400, 400, 400, 340, 280, 220, 160, 100}},
	} {
		t.Run(name, func(t *testing.T) {
			now, written := time.Now(), int64(offset)
			s := newSpeedometer(now, written)
			for i, rate := range tc.rates {
				now, written = now.Add(time.Second), written+rate*mb
				if got := s.add(now, written); got != float64(tc.want[i]*mb) {
					t.Errorf("second %d: got %v, want %d MB/s", i+1, got, tc.want[i])
				}
			}
			if len(s.samples) > 6 {
				t.Error("kept", len(s.samples), "samples")
			}
		})
	}
	now := time.Now()
	if got := newSpeedometer(now, offset).add(now.Add(50*time.Millisecond), offset+mb); got != 20*mb {
		t.Error("short transfer", got)
	}
}

// After a stall, neither the time it took nor the speed before it may count.
func TestSpeedAfterStall(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("waits for a stall")
	}
	const before, after = 4 << 20, 100_000
	f := setup(t)
	f.req.Settings.RequestTimeoutSec = 20
	f.req.Offer.TotalBytes = size(before + 1000*after)
	accept := f.serve(nil)
	f.start()
	peer := accept()
	go io.Copy(io.Discard, peer)
	until := func(what string, ok func(models.Transfer) bool) models.Transfer {
		t.Helper()
		for deadline := time.Now().Add(8 * time.Second); ; time.Sleep(5 * time.Millisecond) {
			if v := f.status(); ok(v) {
				return v
			}
			if time.Now().After(deadline) {
				t.Fatal("never", what)
			}
		}
	}
	peer.Write(random(before))
	until("stalled", func(v models.Transfer) bool { return strings.HasPrefix(v.StatusMessage, "Stalled") })
	stop := make(chan struct{})
	defer close(stop)
	go func() { // At most 1 MB/s.
		chunk := random(after)
		for {
			peer.Write(chunk)
			select {
			case <-stop:
				return
			case <-time.After(100 * time.Millisecond):
			}
		}
	}()
	v := until("resumed", func(v models.Transfer) bool { return v.StatusMessage == "Receiving" && v.ReceivedBytes > before })
	if v.SpeedBps != 0 || v.ETASeconds != nil {
		t.Fatalf("not measured anew: %+v", v)
	}
	v = until("measured", func(v models.Transfer) bool { return v.SpeedBps > 0 })
	if v.SpeedBps < 400_000 || v.SpeedBps > 1_300_000 || v.ETASeconds == nil {
		t.Fatalf("%+v", v)
	}
	f.cancel()
	f.wait()
}

func TestStallAndIdle(t *testing.T) {
	t.Parallel()
	f := setup(t)
	f.req.Settings.RequestTimeoutSec = 1
	f.req.Offer.TotalBytes = size(42)
	accept := f.serve(nil)
	f.start()
	accept()
	start := time.Now()
	if _, err := f.wait(); err == nil || err.Error() != "DCC idle timeout" {
		t.Fatal(err)
	}
	if d := time.Since(start); d < 900*time.Millisecond || d > 3*time.Second {
		t.Fatal(d)
	}
	if testing.Short() {
		return
	}
	for _, config := range []*tls.Config{nil, certificate()} {
		f = setup(t)
		f.req.Settings.RequestTimeoutSec = 20
		f.req.Offer.TotalBytes = size(6)
		accept = f.serve(config)
		f.start()
		peer := accept()
		peer.Write([]byte("abc"))
		for deadline := time.Now().Add(6 * time.Second); f.status().StatusMessage != "Stalled — waiting for data..."; time.Sleep(10 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatal("not reported as stalled")
			}
		}
		if v := f.status(); v.ReceivedBytes != 3 || v.SpeedBps != 0 || v.ETASeconds != nil {
			t.Fatal(v)
		}
		peer.Write([]byte("def"))
		r, err := f.wait()
		check(t, err)
		f.same(r.Path, []byte("abcdef"))
		if v := f.received(); v.StatusMessage != "Receiving" {
			t.Fatal(v)
		}
	}
}

func TestPartialInUse(t *testing.T) {
	f := setup(t)
	f.req.Offer.TotalBytes = size(3)
	accept := f.serve(nil)
	f.start()
	peer := accept()
	if _, err := f.Receive(t.Context(), f.req); err == nil || err.Error() != "Partial file in use" {
		t.Fatal(err)
	}
	peer.Write([]byte("abc"))
	_, err := f.wait()
	check(t, err)
}

// blockMove lets a download start but makes the move to DownloadDir fail.
func (f *fixture) blockMove() (unblock func()) {
	f.Helper()
	check(f, os.Remove(f.DownloadDir))
	check(f, os.WriteFile(f.DownloadDir, nil, 0644))
	return func() { check(f, os.Remove(f.DownloadDir)) }
}

func TestMoveStatus(t *testing.T) {
	for name, total := range map[string]*int64{"known size": size(3), "unknown size": nil} {
		t.Run(name, func(t *testing.T) {
			f := setup(t)
			f.req.Offer.TotalBytes = total
			accept := f.serve(nil)
			f.start()
			peer := accept()
			// A file of known size moves right after its last byte, so block that first.
			peer.Write([]byte("ab"))
			readAck(t, peer, 4)
			unblock := f.blockMove()
			peer.Write([]byte("c"))
			peer.(*net.TCPConn).CloseWrite()
			_, err := f.wait()
			if err == nil || !strings.HasPrefix(err.Error(), "Cannot move to downloads: ") {
				t.Fatal(err)
			}
			v := f.status()
			// Nobody knows whether a file of unknown size is complete.
			if v.StatusMessage != Moving || v.Status != "downloading" || v.ReceivedBytes != 3 || v.FileComplete != (total != nil) {
				t.Fatalf("%+v", v)
			}
			f.same(f.partial(nil), []byte("abc"))
			unblock()
			r, err := f.Finish(t.Context(), f.req, *v.IncompletePath, 3)
			check(t, err)
			if r.Path != filepath.Join(f.DownloadDir, "a file.bin") || r.Bytes != 3 {
				t.Fatal(r)
			}
			f.same(r.Path, []byte("abc"))
		})
	}
}

func TestFinishChecksFile(t *testing.T) {
	f := setup(t)
	path := f.partial([]byte("abc"))
	if _, err := f.Finish(t.Context(), f.req, path, 4); err != ErrFileChanged {
		t.Fatal(err)
	}
	f.same(path, []byte("abc"))
	if _, err := f.Finish(t.Context(), f.req, path+"x", 3); err != ErrFileChanged {
		t.Fatal(err)
	}
	release, err := f.claim(path)
	check(t, err)
	if _, err = f.Finish(t.Context(), f.req, path, 3); err == nil || err == ErrFileChanged {
		t.Fatal(err)
	}
	release()
	f.req.Keep = true
	if r, err := f.Finish(t.Context(), f.req, path, 3); err != nil || r.Path != path {
		t.Fatal(r, err)
	}
}

// Data may be lost if closing the file fails, so it has to be downloaded again.
func TestCloseFailure(t *testing.T) {
	f := setup(t)
	f.req.Offer.TotalBytes = size(3)
	failure := errors.New("lost")
	f.closeFile = func(file *os.File) error { return errors.Join(file.Close(), failure) }
	accept := f.serve(nil)
	f.start()
	accept().Write([]byte("bad"))
	if _, err := f.wait(); !errors.Is(err, failure) {
		t.Fatal(err)
	}
	if v := f.status(); v.FileComplete || v.StatusMessage == Moving {
		t.Fatalf("%+v", v)
	}
	if entries, _ := os.ReadDir(f.DownloadDir); len(entries) != 0 {
		t.Fatal("published", entries)
	}
	f.closeFile = (*os.File).Close
	accept = f.serve(nil)
	f.start()
	accept().Write([]byte("abc")) // The whole file again, without a RESUME.
	r, err := f.wait()
	check(t, err)
	f.same(r.Path, []byte("abc"))
	if len(f.lines) != 0 {
		t.Fatal(f.line())
	}
}
