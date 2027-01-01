package queue

import (
	"archive/tar"
	"bytes"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"webircchat/internal/config"
	"webircchat/internal/models"
)

// until polls, because downloads and extractions run in the background.
func (f *fixture) until(what string, ok func() bool) {
	f.t.Helper()
	for deadline := time.Now().Add(10 * time.Second); !ok(); time.Sleep(2 * time.Millisecond) {
		if time.Now().After(deadline) {
			_, calls := f.fake.take()
			f.t.Fatalf("timeout waiting for %s\n%+v\n%s", what, f.Transfers(), calls)
		}
	}
}

func (f *fixture) get(id string) models.Transfer {
	f.t.Helper()
	v, err := f.Transfer(id)
	check(f.t, err)
	return v
}

func (f *fixture) reach(id, status string) models.Transfer {
	f.t.Helper()
	f.until(status, func() bool { return f.get(id).Status == status })
	return f.get(id)
}

func (f *fixture) settings(fields map[string]any) {
	f.t.Helper()
	patch, err := config.Fields(fields)
	check(f.t, err)
	_, err = f.db.UpdateSettings(patch)
	check(f.t, err)
}

func (f *fixture) calls() string {
	_, calls := f.fake.take()
	return calls
}

// awaitCall waits for a line to the bot and leaves the other calls in place.
func (f *fixture) awaitCall(prefix string) string {
	f.t.Helper()
	var found string
	f.until(prefix, func() bool {
		f.fake.mu.Lock()
		defer f.fake.mu.Unlock()
		for _, call := range f.fake.calls {
			if strings.HasPrefix(call, prefix) {
				found = call
				return true
			}
		}
		return false
	})
	return found
}

// expire makes requests look old enough to time out.
func (f *fixture) expire() {
	f.mu.Lock()
	for i := range f.items {
		f.items[i].UpdatedAt -= 1e7
	}
	f.mu.Unlock()
	f.Tick()
}

type bot struct {
	f *fixture
	l *net.TCPListener
}

func (f *fixture) bot() bot {
	f.t.Helper()
	l, err := net.ListenTCP("tcp", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	check(f.t, err)
	f.t.Cleanup(func() { l.Close() })
	return bot{f, l}
}

func (b bot) port() int { return b.l.Addr().(*net.TCPAddr).Port }

func (b bot) offer(verb, name string, size int) {
	b.f.HandleDCC(b.f.net, "BOT", fmt.Sprintf("DCC %s \"%s\" 2130706433 %d %d", verb, name, b.port(), size))
}

func (b bot) accept() net.Conn {
	b.f.t.Helper()
	check(b.f.t, b.l.SetDeadline(time.Now().Add(5*time.Second)))
	conn, err := b.l.Accept()
	check(b.f.t, err)
	b.f.t.Cleanup(func() { conn.Close() })
	return conn
}

// send offers and delivers a whole file.
func (b bot) send(name string, data []byte) {
	b.f.t.Helper()
	b.offer("SEND", name, len(data))
	_, err := b.accept().Write(data)
	check(b.f.t, err)
}

func ready(t *testing.T) (*fixture, bot) {
	f := setup(t)
	f.fake.setReady(true)
	return f, f.bot()
}

func (f *fixture) downloads() string {
	var names []string
	filepath.WalkDir(f.conf.DownloadDir, func(path string, d os.DirEntry, err error) error {
		if rel, _ := filepath.Rel(f.conf.DownloadDir, path); err == nil && rel != "." {
			names = append(names, rel)
		}
		return nil
	})
	return strings.Join(names, " ")
}

func content(t *testing.T, path ...string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(path...))
	check(t, err)
	return string(data)
}

func TestLifecycle(t *testing.T) {
	f, b := ready(t)
	v := f.add(5)
	if v.Status != "requesting" || v.StatusMessage != "Requesting" {
		t.Fatal(v)
	}
	if calls := f.calls(); calls != "connect,join #a,started Bot,Bot: xdcc send #5" {
		t.Fatal(calls)
	}
	f.HandleNotice(f.net, "other", "no such pack")
	f.HandleNotice(f.net, "bot", "** All Slots Full, Added you to the main queue for pack 5 in position 3. To Remove yourself...")
	if v = f.get(v.ID); v.Status != "waiting_bot" || *v.QueuePosition != 3 || !strings.HasPrefix(v.StatusMessage, "** All Slots") {
		t.Fatal(v)
	}
	f.HandleNotice(f.net, "bot", "You already requested that pack")
	if v = f.get(v.ID); v.Status != "waiting_bot" || v.QueuePosition == nil || *v.QueuePosition != 3 {
		t.Fatal(v)
	}
	b.offer("SEND", "file.bin", 6)
	peer := b.accept()
	peer.Write([]byte("abc"))
	f.reach(v.ID, "downloading")
	if !strings.Contains(f.file(), "file.bin") {
		t.Fatal("queue file misses the filename")
	}
	f.HandleNotice(f.net, "Bot", "invalid pack") // Too late to matter.
	peer.Write([]byte("def"))
	v = f.reach(v.ID, "completed")
	path := filepath.Join(f.conf.DownloadDir, "file.bin")
	if *v.LocalPath != path || v.IncompletePath != nil || v.ReceivedBytes != 6 || *v.TotalBytes != 6 || v.CompletedAt == nil ||
		v.StatusMessage != "Completed" || v.Error != nil || *v.Mode != "active" || *v.ETASeconds != 0 {
		t.Fatalf("%+v", v)
	}
	if content(t, path) != "abcdef" || strings.Contains(f.file(), v.ID) {
		t.Fatal(f.file())
	}
	f.awaitCall("completed Bot")
	if calls := f.calls(); calls != "started Bot,completed Bot" {
		t.Fatal(calls)
	}
}

func TestSlowBotAcknowledgement(t *testing.T) {
	for _, notice := range []string{
		"Pack #52384 is being prepared, please wait...",
		"Preparing queued file from irc.coreirc.net: American Dad 2005 S22",
		"You are already waiting for pack #57855",
		"All slots full (10/10). Queued (position 1/5, total queue: 44/1000)",
		"Preparing file",
		"Position: 12",
	} {
		t.Run(notice, func(t *testing.T) {
			f, b := ready(t)
			id := f.add(52384).ID
			f.calls()
			f.HandleNotice(f.net, "Bot", notice)
			f.expire()
			if v := f.get(id); v.Status != "waiting_bot" || v.StatusMessage != notice || v.Retries != 0 || f.calls() != "" {
				t.Fatal(v)
			}
			b.send("late.bin", []byte("late"))
			f.reach(id, "completed")
		})
	}
}

func TestBotQueueUpdates(t *testing.T) {
	f, _ := ready(t)
	id := f.add(5).ID
	for _, notice := range []string{"Preparing queued file from irc.coreirc.net", "Pack #5 is being prepared", "Sending pack #5"} {
		f.HandleNotice(f.net, "Bot", "Queued (position 1/5, total queue: 44/1000)")
		if v := f.get(id); v.QueuePosition == nil || *v.QueuePosition != 1 {
			t.Fatal(v)
		}
		f.HandleNotice(f.net, "Bot", notice)
		if v := f.get(id); v.Status != "waiting_bot" || v.StatusMessage != notice || v.QueuePosition != nil {
			t.Fatal(v)
		}
	}
	f.HandleNotice(f.net, "Bot", "Invalid pack, removed from queue")
	if v := f.get(id); v.Status != "failed" {
		t.Fatal(v)
	}
}

func TestLimits(t *testing.T) {
	f := setup(t)
	f.fake.setReady(true)
	add := func(bot string, pack int) string {
		v, err := f.Enqueue(Request{NetworkID: f.net, Bot: bot, PackNumber: pack})
		check(t, err)
		return v.ID
	}
	status := func() string {
		var out []string
		for _, v := range f.Transfers() {
			out = append(out, v.Status)
		}
		return strings.Join(out, " ")
	}
	first := add("A", 1)
	second := add("a", 2)
	add("B", 3)
	add("C", 4)
	if got := status(); got != "requesting queued requesting queued" {
		t.Fatal(got)
	}
	_, err := f.Cancel(first)
	check(t, err)
	if got := status(); got != "cancelled requesting requesting queued" {
		t.Fatal(got)
	}
	f.HandleNotice(f.net, "A", "Added to queue")
	f.calls()
	_, err = f.Pause(second)
	check(t, err)
	if got, calls := status(), f.calls(); got != "cancelled paused requesting requesting" || calls != "a: xdcc remove,C: xdcc send #4" {
		t.Fatal(got, calls)
	}
	f.settings(map[string]any{"maxConcurrentDownloads": 5, "maxPerBot": 2})
	add("b", 5)
	add("b", 6)
	if got := status(); got != "cancelled paused requesting requesting requesting queued" {
		t.Fatal(got)
	}
	// Nothing is requested before the channel is joined.
	f.fake.setReady(false)
	id := add("D", 7)
	if f.get(id).Status != "queued" {
		t.Fatal(status())
	}
	f.calls()
	f.fake.setReady(true)
	f.Tick()
	if f.get(id).Status != "requesting" || f.calls() != "D: xdcc send #7" {
		t.Fatal(status())
	}
}

func TestSSLFallback(t *testing.T) {
	f := setup(t)
	f.fake.setReady(true)
	items, err := f.Import("/msg Bot xdcc ssend #1", Request{NetworkID: f.net})
	check(t, err)
	id := items[0].ID
	if calls := f.calls(); !strings.HasSuffix(calls, "Bot: xdcc ssend #1") || items[0].Status != "requesting" {
		t.Fatal(calls)
	}
	f.HandleNotice(f.net, "Bot", "** Unknown command: SSEND")
	if v := f.get(id); f.calls() != "Bot: xdcc send #1" || v.Status != "requesting" || v.Retries != 0 || !v.PlainFallback || !strings.Contains(v.StatusMessage, "falling back") {
		t.Fatal(v)
	}
	// Refusing plain SEND as well is final.
	f.HandleNotice(f.net, "Bot", "Sorry, this command is unsupported")
	if v := f.get(id); v.Status != "failed" || v.Retries != 0 {
		t.Fatal(v)
	}
	// Retry starts over with SSEND, and silence counts as unsupported.
	_, err = f.Retry(id)
	check(t, err)
	f.expire()
	if v := f.get(id); v.Retries != 0 || v.Status != "requesting" || !v.PlainFallback || f.calls() != "connect,Bot: xdcc ssend #1,Bot: xdcc send #1" {
		t.Fatal(v)
	}
	f.expire()
	if v := f.get(id); v.Retries != 1 {
		t.Fatal(v)
	}
	_, err = f.Cancel(id)
	check(t, err)
	f.settings(map[string]any{"preferSslDcc": true})
	f.calls()
	second := f.add(2)
	if calls := f.calls(); !strings.HasSuffix(calls, "Bot: xdcc ssend #2") {
		t.Fatal(calls)
	}
	f.expire()
	f.HandleNotice(f.net, "Bot", "Preparing file from pack #2")
	if v := f.get(second.ID); v.Status != "waiting_bot" || v.Retries != 0 || !v.PlainFallback {
		t.Fatal(v)
	}
}

func TestSSLDownload(t *testing.T) {
	f, b := ready(t)
	f.settings(map[string]any{"preferSslDcc": true})
	id := f.add(1).ID
	sample := httptest.NewTLSServer(nil)
	defer sample.Close()
	go func() {
		conn, err := b.l.Accept()
		if err == nil {
			conn = tls.Server(conn, &tls.Config{Certificates: sample.TLS.Certificates})
			conn.Write([]byte("secret"))
			io.Copy(io.Discard, conn)
			conn.Close()
		}
	}()
	b.offer("SSEND", "s.bin", 6)
	if v := f.reach(id, "completed"); content(t, *v.LocalPath) != "secret" || *v.Mode != "active_ssl" {
		t.Fatal(v)
	}
}

func TestRetries(t *testing.T) {
	f := setup(t)
	f.fake.setReady(true)
	f.settings(map[string]any{"retryCount": 1})
	f.setRetryDelay(50 * time.Millisecond)
	id := f.add(2).ID
	f.calls()
	f.expire()
	v := f.get(id)
	if v.Status != "queued" || v.Retries != 1 || *v.Error != "Request timed out" || v.StatusMessage != "Request timed out — retrying in 1s" || f.calls() != "" {
		t.Fatal(v)
	}
	f.reach(id, "requesting") // The ticker retries without help.
	if f.calls() != "Bot: xdcc send #2" {
		t.Fatal("not requested again")
	}
	f.expire()
	if v = f.get(id); v.Status != "failed" || v.Retries != 1 {
		t.Fatal(v)
	}
	list, err := f.alerts.List()
	check(t, err)
	if len(list) != 1 || list[0].Key != "xdcc:"+id || list[0].Title != "Download failed" || list[0].Message != "Bot #2: Request timed out" ||
		list[0].Target != "Bot" || list[0].NetworkName == "" {
		t.Fatal(list)
	}
	v, err = f.Retry(id)
	check(t, err)
	if v.Status != "requesting" || v.Retries != 0 || v.Error != nil {
		t.Fatal(v)
	}
	f.HandleNotice(f.net, "Bot", "** Invalid Pack Number, Try Again")
	if v = f.get(id); v.Status != "failed" || v.Retries != 0 {
		t.Fatal("must not retry", v)
	}
}

func TestPauseResumeRestart(t *testing.T) {
	f, b := ready(t)
	id := f.add(42).ID
	b.offer("SEND", "part.bin", 10)
	peer := b.accept()
	peer.Write([]byte("abc"))
	_, err := io.ReadFull(peer, make([]byte, 4)) // The ACK follows the write to disk.
	check(t, err)
	f.calls()
	v, err := f.Pause(id)
	check(t, err)
	if v.Status != "paused" || f.calls() != "Bot: xdcc cancel" {
		t.Fatal(v)
	}
	v, err = f.Resume(id)
	check(t, err)
	f.reach(id, "requesting")
	b.offer("SEND", "part.bin", 10)
	line := f.awaitCall("Bot CTCP DCC RESUME")
	if line != fmt.Sprintf("Bot CTCP DCC RESUME part.bin %d 3", b.port()) {
		t.Fatal(line)
	}
	f.HandleDCC(f.net, "bot", fmt.Sprintf("DCC ACCEPT part.bin %d 3", b.port()))
	peer = b.accept()
	f.reach(id, "downloading")
	f.restart()
	if _, err = peer.Read(make([]byte, 1)); err == nil {
		t.Fatal("shutdown must close the connection")
	}
	v = f.get(id)
	if v.Status != "paused" || v.ReceivedBytes != 3 || v.Filename != "part.bin" || content(t, f.conf.IncompleteDir, "part.bin") != "abc" {
		t.Fatal(v)
	}
	// Finish it after the restart.
	_, err = f.Resume(id)
	check(t, err)
	f.fake.take()
	b.offer("SEND", "part.bin", 10)
	f.awaitCall("Bot CTCP DCC RESUME")
	f.HandleDCC(f.net, "bot", fmt.Sprintf("DCC ACCEPT part.bin %d 3", b.port()))
	b.accept().Write([]byte("defghij"))
	if v = f.reach(id, "completed"); content(t, *v.LocalPath) != "abcdefghij" {
		t.Fatal(v)
	}
}

func TestFailedDownloadRetries(t *testing.T) {
	f, b := ready(t)
	id := f.add(1).ID
	b.offer("SEND", "x.bin", 10)
	peer := b.accept()
	peer.Write([]byte("abc"))
	peer.(*net.TCPConn).CloseWrite()
	f.until("retry", func() bool { v := f.get(id); return v.Status == "requesting" && v.Retries == 1 })
	b.offer("SEND", "x.bin", 10)
	f.awaitCall("Bot CTCP DCC RESUME x.bin")
	check(t, f.Remove(id)) // While waiting for the bot.
	f.until("cleanup", func() bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		return len(f.live) == 0
	})
	if len(f.Transfers()) != 0 || f.downloads() != "" || content(t, f.conf.IncompleteDir, "x.bin") != "abc" {
		t.Fatal(f.Transfers())
	}
}

func TestPromptRequestedPack(t *testing.T) {
	f, b := ready(t)
	f.settings(map[string]any{"autoAcceptPolicy": "prompt"})
	id := f.add(5).ID
	b.offer("SEND", "five.bin", 3)
	offers := f.Offers()
	if len(offers) != 1 || f.get(id).StatusMessage != "Awaiting DCC approval" {
		t.Fatal(offers, f.Transfers())
	}
	// The offer has its own deadline. Late bot replies and the original
	// request timeout must not trigger a retry while the user decides.
	f.HandleNotice(f.net, "Bot", "invalid pack")
	f.expire()
	v, err := f.Accept(offers[0].ID)
	check(t, err)
	if v.ID != id || v.PackNumber != 5 || v.Retries != 0 || len(f.Transfers()) != 1 || len(f.Offers()) != 0 {
		t.Fatal(v, f.Transfers())
	}
	b.accept().Write([]byte("abc"))
	f.reach(id, "completed")

	id = f.add(6).ID
	b.offer("SEND", "six.bin", 3)
	offer := f.Offers()[0]
	check(t, f.Reject(offer.ID))
	if _, err := f.Accept(offer.ID); err == nil || f.get(id).Status != "cancelled" {
		t.Fatal(f.Transfers())
	}

	id = f.add(7).ID
	b.offer("SEND", "seven.bin", 3)
	f.mu.Lock()
	f.offers[0].ExpiresAt = now() - 1
	f.mu.Unlock()
	f.Tick()
	if len(f.Offers()) != 0 || f.get(id).Status != "failed" {
		t.Fatal(f.Offers(), f.Transfers())
	}
}

func TestPromptQueuedPack(t *testing.T) {
	f, b := ready(t)
	f.settings(map[string]any{"autoAcceptPolicy": "prompt", "maxConcurrentDownloads": 1})
	first := f.add(1).ID
	second := f.add(2).ID
	b.offer("SEND", "first.bin", 3)
	b.offer("SEND", "second.bin", 3)
	offers := f.Offers()
	if len(offers) != 2 {
		t.Fatal(offers)
	}
	v, err := f.Accept(offers[1].ID)
	check(t, err)
	if v.ID != second || v.Status != "queued" {
		t.Fatal(v)
	}
	_, err = f.Pause(first)
	check(t, err)
	if len(f.Offers()) != 0 {
		t.Fatal(f.Offers())
	}
	b.accept().Write([]byte("abc"))
	f.reach(second, "completed")
}

func TestPendingOffers(t *testing.T) {
	f, b := ready(t)
	f.HandleDCC(f.net, "Bot", "DCC SEND ../.. 1 2 3") // Malformed.
	for _, policy := range []string{"requested_only", "prompt"} {
		f.settings(map[string]any{"autoAcceptPolicy": policy, "requestTimeoutSec": 5})
		b.offer("SEND", policy+".bin", 3)
		offers := f.Offers()
		if len(offers) != 1 || offers[0].Filename != policy+".bin" || *offers[0].TotalBytes != 3 || offers[0].ExpiresAt <= now() || len(f.Transfers()) > 1 {
			t.Fatal(offers)
		}
		if policy == "prompt" {
			check(t, f.Reject(offers[0].ID))
			if _, err := f.Accept(offers[0].ID); err == nil || len(f.Offers()) != 0 {
				t.Fatal("accepted a rejected offer")
			}
			continue
		}
		v, err := f.Accept(offers[0].ID)
		check(t, err)
		b.accept().Write([]byte("abc"))
		if v = f.reach(v.ID, "completed"); v.PackNumber != 0 || content(t, *v.LocalPath) != "abc" || len(f.Offers()) != 0 {
			t.Fatal(v)
		}
	}
	// Offers expire.
	b.offer("SEND", "late.bin", 3)
	f.mu.Lock()
	f.offers[0].ExpiresAt = now() - 1
	f.mu.Unlock()
	f.fake.take()
	f.Tick()
	if events, _ := f.fake.take(); len(f.Offers()) != 0 || !strings.Contains(events, "offer_removed") {
		t.Fatal(events)
	}
	// "all" takes everything, within the limits.
	f.settings(map[string]any{"autoAcceptPolicy": "all"})
	b.offer("SEND", "one.bin", 3)
	b.offer("SEND", "two.bin", 3)
	items := f.Transfers()
	if len(items) != 3 || items[2].Status != "queued" || len(f.Offers()) != 0 {
		t.Fatal(items)
	}
	b.accept().Write([]byte("one"))
	f.reach(items[1].ID, "completed")
	b.accept().Write([]byte("two"))
	if v := f.reach(items[2].ID, "completed"); content(t, *v.LocalPath) != "two" {
		t.Fatal(v)
	}
}

// An accepted offer lives in memory only.
func TestOfferAfterRestart(t *testing.T) {
	f := setup(t)
	f.HandleDCC(f.net, "Bot", "DCC SEND x 1 2 3")
	v, err := f.Accept(f.Offers()[0].ID)
	check(t, err)
	_, err = f.SetAutoResume(v.ID, true)
	check(t, err)
	f.restart()
	f.fake.setReady(true)
	f.Tick()
	if v = f.get(v.ID); v.Status != "failed" || *v.Error != "Offer expired" {
		t.Fatal(v)
	}
}

func TestOfferForQueuedTransfer(t *testing.T) {
	f, b := ready(t)
	f.settings(map[string]any{"maxConcurrentDownloads": 1})
	first := f.add(1).ID
	v, err := f.Enqueue(Request{NetworkID: f.net, Bot: "Late", PackNumber: 2})
	check(t, err)
	for range 2 {
		f.HandleDCC(f.net, "Late", fmt.Sprintf("DCC SEND late.bin 2130706433 %d 3", b.port()))
	}
	if v = f.get(v.ID); v.Status != "queued" || len(f.Offers()) != 0 {
		t.Fatal(v)
	}
	f.fake.take()
	_, err = f.Cancel(first)
	check(t, err)
	b.accept().Write([]byte("abc"))
	f.reach(v.ID, "completed")
	if calls := f.calls(); strings.Contains(calls, "Late: xdcc send") {
		t.Fatal("requested despite the offer", calls)
	}
}

func TestOnTransferCompletedWaitsForLast(t *testing.T) {
	f, b := ready(t)
	first, second := f.add(1).ID, f.add(2).ID
	f.calls()
	b.send("1.bin", []byte("1"))
	f.reach(first, "completed")
	f.reach(second, "requesting")
	if calls := f.calls(); strings.Contains(calls, "completed") {
		t.Fatal(calls)
	}
	b.send("2.bin", []byte("2"))
	f.reach(second, "completed")
	f.awaitCall("completed Bot")
}

func TestChatClosing(t *testing.T) {
	// done completes one transfer, runs the change during the delay, ends the
	// delay and checks how often the chat closed.
	done := func(t *testing.T, during func(f *fixture, b bot), closes int) {
		t.Helper()
		f, b := ready(t)
		f.setCloseDelay(time.Hour)
		id := f.add(1).ID
		b.send("1.bin", []byte("1"))
		f.reach(id, "completed")
		f.mu.Lock()
		first := f.closing[botKey(f.net, "Bot")]
		f.mu.Unlock()
		during(f, b)
		f.mu.Lock()
		first.Reset(0)
		for _, timer := range f.closing {
			timer.Reset(0)
		}
		f.mu.Unlock()
		if closes > 0 {
			f.awaitCall("completed Bot")
		}
		time.Sleep(20 * time.Millisecond) // for calls that must not happen
		if calls := f.calls(); strings.Count(calls, "completed Bot") != closes {
			t.Fatal(calls)
		}
	}
	offer := func(f *fixture) {
		f.HandleDCC(f.net, "BOT", `DCC SEND "other.bin" 2130706433 5000 9`)
	}
	for _, tt := range []struct {
		name   string
		during func(f *fixture, b bot)
		closes int
	}{
		{"nothing", func(*fixture, bot) {}, 1},
		{"turned off", func(f *fixture, _ bot) { f.settings(map[string]any{"autoCloseBotChats": false}) }, 0},
		{"another bot", func(f *fixture, _ bot) {
			_, err := f.Enqueue(Request{NetworkID: f.net, Bot: "Bot2", PackNumber: 2})
			check(f.t, err)
		}, 1},
		{"requested", func(f *fixture, _ bot) { f.add(2) }, 0},
		{"queued", func(f *fixture, _ bot) { f.fake.setReady(false); f.add(2) }, 0},
		{"paused", func(f *fixture, _ bot) {
			_, err := f.Pause(f.add(2).ID)
			check(f.t, err)
		}, 0},
		{"cancelled", func(f *fixture, _ bot) {
			_, err := f.Cancel(f.add(2).ID)
			check(f.t, err)
		}, 0},
		{"failed", func(f *fixture, _ bot) {
			id := f.add(2).ID
			f.HandleNotice(f.net, "Bot", "Invalid pack")
			f.reach(id, "failed")
		}, 0},
		{"offered", func(f *fixture, _ bot) { offer(f) }, 0},
		{"removed from the list", func(f *fixture, _ bot) { check(f.t, f.Clear()) }, 1},
		{"last of several", func(f *fixture, b bot) {
			id := f.add(2).ID
			b.send("2.bin", []byte("2"))
			f.reach(id, "completed")
		}, 1},
		{"network removed", func(f *fixture, _ bot) { check(f.t, f.RemoveNetwork(f.net)) }, 0},
	} {
		t.Run(tt.name, func(t *testing.T) { done(t, tt.during, tt.closes) })
	}
}

func TestChatStaysOpen(t *testing.T) {
	finish := func(t *testing.T, prepare func(f *fixture)) {
		f, b := ready(t)
		f.settings(map[string]any{"maxPerBot": 2})
		id := f.add(1).ID
		prepare(f)
		b.send("1.bin", []byte("1"))
		f.reach(id, "completed")
		time.Sleep(50 * time.Millisecond)
		if calls := f.calls(); strings.Contains(calls, "completed") {
			t.Fatal(calls)
		}
	}
	t.Run("turned off", func(t *testing.T) {
		finish(t, func(f *fixture) { f.settings(map[string]any{"autoCloseBotChats": false}) })
	})
	t.Run("paused transfer", func(t *testing.T) {
		finish(t, func(f *fixture) {
			_, err := f.Pause(f.add(2).ID)
			check(t, err)
		})
	})
	t.Run("pending offer", func(t *testing.T) {
		finish(t, func(f *fixture) {
			f.AddOffer(models.PendingDccOffer{ID: "o", NetworkID: f.net, Bot: "bOT", ExpiresAt: now() + 1e6})
		})
	})
	t.Run("failed and cancelled", func(t *testing.T) {
		f, _ := ready(t)
		f.add(1)
		f.HandleNotice(f.net, "Bot", "Invalid pack")
		_, err := f.Cancel(f.add(2).ID)
		check(t, err)
		time.Sleep(50 * time.Millisecond)
		if calls := f.calls(); strings.Contains(calls, "completed") {
			t.Fatal(calls)
		}
	})
}

func TestShutdownDuringChatCloseDelay(t *testing.T) {
	f, b := ready(t)
	f.setCloseDelay(time.Hour)
	id := f.add(1).ID
	b.send("1.bin", []byte("1"))
	f.reach(id, "completed")
	closed := make(chan struct{})
	go func() { f.Close(); close(closed) }()
	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Fatal("Close waits for the delay")
	}
	if calls := f.calls(); strings.Contains(calls, "completed") {
		t.Fatal(calls)
	}
}

func tarball(t *testing.T, names ...string) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := tar.NewWriter(&buf)
	for _, name := range names {
		check(t, w.WriteHeader(&tar.Header{Name: name, Mode: 0644, Size: int64(len(name))}))
		_, err := io.WriteString(w, name)
		check(t, err)
	}
	check(t, w.Close())
	return buf.Bytes()
}

func TestAutoExtract(t *testing.T) {
	f, b := ready(t)
	f.settings(map[string]any{"autoExtract": true, "deleteArchiveAfterExtract": true})
	id := f.add(1).ID
	f.calls()
	b.send("Show.S01E01.tar", tarball(t, "a.txt", "b.txt"))
	v := f.reach(id, "completed")
	if v.StatusMessage != "Completed · Extracted to Show.S01E01 (source deleted)" || *v.LocalPath != filepath.Join(f.conf.DownloadDir, "Show.S01E01") || v.IncompletePath != nil {
		t.Fatal(v)
	}
	if got := f.downloads(); got != "Show.S01E01 Show.S01E01/a.txt Show.S01E01/b.txt" {
		t.Fatal(got)
	}
	if left, _ := os.ReadDir(f.conf.IncompleteDir); len(left) != 0 {
		t.Fatal(left)
	}
	f.awaitCall("completed Bot")
	events, calls := f.fake.take()
	if !strings.Contains(events, `"status":"extracting"`) || !strings.Contains(events, "Extracting Show.S01E01.tar…") || !strings.HasSuffix(calls, "completed Bot") {
		t.Fatal(events, calls)
	}
	// Without deletion the archive is published too.
	f.settings(map[string]any{"deleteArchiveAfterExtract": false})
	id = f.add(2).ID
	b.send("one.tar", tarball(t, "one.txt"))
	if v = f.reach(id, "completed"); v.StatusMessage != "Completed · Extracted to one.txt" || filepath.Base(*v.LocalPath) != "one.tar" {
		t.Fatal(v)
	}
	// A broken or dangerous archive still completes, with an alert.
	for name, data := range map[string][]byte{"broken.tar": []byte("nope"), "evil.tar": tarball(t, "../evil.txt")} {
		id = f.add(3).ID
		b.send(name, data)
		v = f.reach(id, "completed")
		if !strings.HasPrefix(v.StatusMessage, "Completed (extraction failed: ") || content(t, *v.LocalPath) != string(data) || filepath.Dir(*v.LocalPath) != f.conf.DownloadDir {
			t.Fatal(v)
		}
		list, err := f.alerts.List()
		check(t, err)
		if list[0].Key != "extract:"+id || list[0].Title != "Archive extraction failed" || !strings.HasPrefix(list[0].Message, name+": ") {
			t.Fatal(list)
		}
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(f.conf.DownloadDir), "evil.txt")); err == nil {
		t.Fatal("escaped")
	}
	// Other files are published directly.
	id = f.add(4).ID
	b.send("movie.mkv", []byte("film"))
	if v = f.reach(id, "completed"); v.StatusMessage != "Completed" {
		t.Fatal(v)
	}
}

// slowTar replaces tar until the returned function is called.
func slowTar(t *testing.T) (release func()) {
	real, err := exec.LookPath("tar")
	check(t, err)
	dir := t.TempDir()
	gate := filepath.Join(dir, "gate")
	script := fmt.Sprintf("#!/bin/sh\nwhile [ ! -e %s ]; do sleep 0.01; done\nexec %s \"$@\"\n", gate, real)
	check(t, os.WriteFile(filepath.Join(dir, "tar"), []byte(script), 0755))
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	return func() { check(t, os.WriteFile(gate, nil, 0644)) }
}

func TestExtractionIsSerialAndCancellable(t *testing.T) {
	f, b := ready(t)
	release := slowTar(t)
	f.settings(map[string]any{"autoExtract": true})
	var ids []string
	for i := range 3 {
		id := f.add(i + 1).ID
		b.send(fmt.Sprintf("%d.tar", i), tarball(t, fmt.Sprintf("%d.txt", i)))
		f.reach(id, "extracting")
		ids = append(ids, id)
	}
	f.until("first extraction", func() bool { return strings.HasPrefix(f.get(ids[0]).StatusMessage, "Extracting") })
	time.Sleep(50 * time.Millisecond)
	if v := f.get(ids[1]); v.StatusMessage != "Queued for extraction…" {
		t.Fatal(v)
	}
	// Removing a running extraction keeps the archive.
	check(t, f.Remove(ids[0]))
	f.until("rescued archive", func() bool { return f.downloads() == "0.tar" })
	f.until("second extraction", func() bool { return strings.HasPrefix(f.get(ids[1]).StatusMessage, "Extracting") })
	release()
	f.reach(ids[1], "completed")
	f.reach(ids[2], "completed")
	if got := f.downloads(); got != "0.tar 1.tar 1.txt 2.tar 2.txt" {
		t.Fatal(got)
	}
}

func TestInterruptedExtraction(t *testing.T) {
	f, b := ready(t)
	slowTar(t)
	f.settings(map[string]any{"autoExtract": true})
	id := f.add(1).ID
	data := tarball(t, "x")
	b.send("x.tar", data)
	f.until("extraction", func() bool { return strings.HasPrefix(f.get(id).StatusMessage, "Extracting") })
	// A crash also leaves a staging directory.
	stale := filepath.Join(f.conf.IncompleteDir, ".extract-0f8fad5b-d9cb-469f-a165-70867728950e")
	check(t, os.MkdirAll(filepath.Join(stale, "out"), 0755))
	f.restart()
	f.until("recovery", func() bool {
		_, err := os.Stat(stale)
		return f.get(id).IncompletePath == nil && errors.Is(err, os.ErrNotExist)
	})
	v := f.get(id)
	if v.Status != "completed" || v.StatusMessage != "Completed (extraction interrupted on restart)" || v.CompletedAt == nil || content(t, *v.LocalPath) != string(data) {
		t.Fatal(v)
	}
	if left, _ := os.ReadDir(f.conf.IncompleteDir); len(left) != 0 || f.downloads() != "x.tar" {
		t.Fatal(left, f.downloads())
	}
}

func TestRarSetCoordination(t *testing.T) {
	if _, err := exec.LookPath("unrar"); err != nil {
		t.Skip("unrar is not installed")
	}
	read := func(name string) []byte { return []byte(content(t, "../extractor/testdata", name)) }
	for name, volumes := range map[string][]string{
		"new names": {"Set.part1.rar", "Set.part3.rar", "Set.part2.rar"},
		"old names": {"old.rar", "old.r00"},
	} {
		t.Run(name, func(t *testing.T) {
			f, b := ready(t)
			f.settings(map[string]any{"autoExtract": true, "deleteArchiveAfterExtract": true})
			var ids []string
			for i, volume := range volumes {
				v, err := f.Enqueue(Request{NetworkID: f.net, Bot: "Bot", PackNumber: i + 1, Filename: volume})
				check(t, err)
				ids = append(ids, v.ID)
			}
			for i, volume := range volumes {
				f.reach(ids[i], "requesting")
				b.send(volume, read(volume))
				v := f.reach(ids[i], "completed")
				last := i == len(volumes)-1
				if extracted := strings.Contains(v.StatusMessage, "Extracted to"); extracted != last {
					t.Fatal(volume, v.StatusMessage)
				}
			}
			if got := f.downloads(); strings.Contains(got, ".r") || !strings.Contains(got, "numbers.txt") {
				t.Fatal(got)
			}
		})
	}
	// Volumes requested one by one: each attempt waits for the rest quietly.
	f, b := ready(t)
	f.settings(map[string]any{"autoExtract": true})
	for i, want := range []string{"Completed · Waiting for the other RAR volumes", "Completed · Waiting for the other RAR volumes", "Completed · Extracted to Set"} {
		id := f.add(i + 1).ID
		volume := fmt.Sprintf("Set.part%d.rar", i+1)
		b.send(volume, read(volume))
		if v := f.reach(id, "completed"); v.StatusMessage != want {
			t.Fatal(volume, v.StatusMessage)
		}
	}
	if list, _ := f.alerts.List(); len(list) != 0 {
		t.Fatal(list)
	}
	f.until("earlier volumes", func() bool { return f.Transfers()[0].StatusMessage == "Completed · Extracted to Set" })
}

func TestDuplicateOffer(t *testing.T) {
	f, b := ready(t)
	f.settings(map[string]any{"autoAcceptPolicy": "all"})
	id := f.add(1).ID
	b.offer("SEND", "x.bin", 3)
	b.offer("SEND", "x.bin", 3)
	peer := b.accept()
	f.reach(id, "downloading")
	f.HandleDCC(f.net, "bot", fmt.Sprintf("DCC SEND x.bin 2130706433 %d 3", b.port()))
	if len(f.Transfers()) != 1 || len(f.Offers()) != 0 {
		t.Fatal(f.Transfers(), f.Offers())
	}
	peer.Write([]byte("abc"))
	f.reach(id, "completed")
}

func TestDialFailureCancelsBeforeRetry(t *testing.T) {
	f, b := ready(t)
	id := f.add(2).ID
	f.calls()
	check(t, b.l.Close())
	b.offer("SEND", "x.bin", 3)
	f.until("retry", func() bool { return f.get(id).Retries == 1 })
	events, calls := f.fake.take()
	if !strings.Contains(events, fmt.Sprintf("Connecting to 127.0.0.1:%d…", b.port())) || calls != "started Bot,Bot: xdcc cancel,Bot: xdcc send #2" {
		t.Fatal(events, calls)
	}
}

// Bots stop every transfer on "xdcc cancel".
func TestDialFailureSparesRunningTransfer(t *testing.T) {
	f, b := ready(t)
	f.settings(map[string]any{"maxConcurrentDownloads": 5, "maxPerBot": 2})
	good := f.add(1).ID
	b.offer("SEND", "good.bin", 6)
	peer := b.accept()
	peer.Write([]byte("abc"))
	f.reach(good, "downloading")
	bad := f.add(2).ID
	f.calls()
	dead := f.bot()
	check(t, dead.l.Close())
	dead.offer("SEND", "bad.bin", 3)
	f.until("retry", func() bool { return f.get(bad).Retries == 1 })
	if calls := f.calls(); strings.Contains(calls, "cancel") {
		t.Fatal(calls)
	}
	peer.Write([]byte("def"))
	f.reach(good, "completed")
}

// shareBot starts one download and leaves two more packs waiting at the bot.
func shareBot(t *testing.T) (f *fixture, b bot, peer net.Conn, ids [3]string) {
	f, b = ready(t)
	f.settings(map[string]any{"maxConcurrentDownloads": 9, "maxPerBot": 3})
	ids[0] = f.add(1).ID
	b.offer("SEND", "one.bin", 6)
	peer = b.accept()
	peer.Write([]byte("abc"))
	f.reach(ids[0], "downloading")
	for i, name := range []string{"Two Words.bin", "three.bin"} {
		v, err := f.Enqueue(Request{NetworkID: f.net, Bot: "Bot", PackNumber: i + 2, Filename: name})
		check(t, err)
		ids[i+1] = v.ID
		// Notices name no pack, so they cannot set up several waiting ones.
		f.mu.Lock()
		f.set(slices.IndexFunc(f.items, func(t models.Transfer) bool { return t.ID == v.ID }), func(t *models.Transfer) {
			t.Status, t.StatusMessage = "waiting_bot", "Added to queue"
		})
		f.unlock()
	}
	f.calls()
	return
}

func TestStopRunningSparesOthers(t *testing.T) {
	for name, stop := range map[string]func(*fixture, string) error{
		"pause":  func(f *fixture, id string) error { _, err := f.Pause(id); return err },
		"cancel": func(f *fixture, id string) error { _, err := f.Cancel(id); return err },
		"remove": func(f *fixture, id string) error { return f.Remove(id) },
	} {
		t.Run(name, func(t *testing.T) {
			f, _, peer, ids := shareBot(t)
			check(t, stop(f, ids[0]))
			check(t, peer.SetReadDeadline(time.Now().Add(5*time.Second)))
			if _, err := io.Copy(io.Discard, peer); errors.Is(err, os.ErrDeadlineExceeded) {
				t.Fatal("connection still open")
			}
			f.HandleNotice(f.net, "Bot", "** Closing Connection: Connection Lost")
			f.HandleNotice(f.net, "Bot", "Cancelled all requests: removed 0 queued, stopped 1 transfer(s)")
			f.Tick()
			for _, id := range ids[1:] {
				if v := f.get(id); v.Status != "waiting_bot" || v.Retries != 0 || v.StatusMessage != "Added to queue" {
					t.Fatal(v)
				}
			}
			if calls := f.calls(); calls != "" {
				t.Fatal(calls)
			}
		})
	}
}

func TestStopWaitingTellsBotLater(t *testing.T) {
	f, b, peer, ids := shareBot(t)
	f.settings(map[string]any{"autoAcceptPolicy": "all"})
	_, err := f.Cancel(ids[1])
	check(t, err)
	// The bot was not told, so neither its offer nor its timeout may reach others.
	b.offer("SEND", "Two_Words.bin", 3)
	f.HandleNotice(f.net, "Bot", "** Closing Connection: DCC Timeout (180 Sec Timeout)")
	if v := f.get(ids[2]); v.Status != "waiting_bot" || v.Retries != 0 || len(f.Transfers()) != 3 || f.calls() != "" {
		t.Fatal(f.Transfers())
	}
	_, err = f.Pause(ids[2])
	check(t, err)
	if calls := f.calls(); calls != "" {
		t.Fatal(calls)
	}
	peer.Write([]byte("def"))
	f.reach(ids[0], "completed")
	if line := f.awaitCall("Bot: "); line != "Bot: xdcc remove" {
		t.Fatal(line)
	}
	if calls := f.calls(); strings.Count(calls, "xdcc") != 1 {
		t.Fatal(calls)
	}
}

func TestStoppedPackRequestedAgain(t *testing.T) {
	f, b, peer, ids := shareBot(t)
	_, err := f.Pause(ids[1])
	check(t, err)
	_, err = f.Resume(ids[1])
	check(t, err)
	f.reach(ids[1], "requesting")
	_, err = f.Pause(ids[2])
	check(t, err)
	b.send("Two_Words.bin", []byte("abc"))
	f.reach(ids[1], "completed")
	f.calls()
	peer.Write([]byte("def"))
	f.reach(ids[0], "completed")
	if line := f.awaitCall("Bot: "); line != "Bot: xdcc remove" { // For the third pack.
		t.Fatal(line)
	}
}

// The bot's answer to a stop must not fail the pack requested right after it.
func TestStopConfirmationSparesNextRequest(t *testing.T) {
	f, _ := ready(t)
	first, next := f.add(1).ID, f.add(2).ID
	f.HandleNotice(f.net, "Bot", "Added to queue")
	f.calls()
	_, err := f.Cancel(first)
	check(t, err)
	if calls := f.calls(); calls != "Bot: xdcc remove,Bot: xdcc send #2" {
		t.Fatal(calls)
	}
	f.HandleNotice(f.net, "Bot", "Cancelled all requests: removed 1 queued, stopped 0 transfer(s)")
	f.HandleNotice(f.net, "Bot", "** Closing Connection: Transfer cancelled")
	if v := f.get(next); v.Status != "requesting" || v.Retries != 0 {
		t.Fatal(v)
	}
	f.HandleNotice(f.net, "Bot", "** Invalid pack, removed from queue")
	if v := f.get(next); v.Status != "failed" {
		t.Fatal(v)
	}
}

func TestBotAbortWhileWaiting(t *testing.T) {
	f, _ := ready(t)
	f.setRetryDelay(time.Minute)
	id := f.add(1).ID
	f.HandleNotice(f.net, "bot", "You already requested that pack")
	f.HandleNotice(f.net, "bot", "** You have a DCC pending, ... (150 seconds remaining until timeout)")
	if v := f.get(id); v.Status != "waiting_bot" || v.Retries != 0 {
		t.Fatal(v)
	}
	notice := "** Closing Connection: DCC Timeout (180 Sec Timeout)"
	f.HandleNotice(f.net, "bot", notice)
	if v := f.get(id); v.Status != "queued" || v.Retries != 1 || v.Error == nil || *v.Error != notice {
		t.Fatal(v)
	}
}

func (f *fixture) announce(bot string, numbers ...int) {
	f.t.Helper()
	m := models.Message{NetworkID: f.net, Target: "#a", Type: "privmsg", FromNick: bot, IsAnnounce: true, Timestamp: now()}
	for _, n := range numbers {
		m.DetectedPacks = append(m.DetectedPacks, models.Pack{Bot: bot, PackNumber: n, Filename: fmt.Sprint(bot, n)})
	}
	_, err := f.db.Message(m)
	check(f.t, err)
}

func (f *fixture) indexed(bot string, number int) bool {
	_, _, err := f.db.PackInfo(f.net, bot, number)
	return err == nil
}

func TestMissingPackLeavesIndex(t *testing.T) {
	for _, notice := range []string{"** \x02Invalid Pack Number\x02, Try Again", "No such pack", "Pack #5 does not exist"} {
		t.Run(notice, func(t *testing.T) {
			f, _ := ready(t)
			f.announce("Bot", 4, 5)
			f.announce("Other", 5)
			id := f.add(5).ID
			f.HandleNotice(f.net, "Other", notice)
			if !f.indexed("Bot", 5) || !f.indexed("Other", 5) {
				t.Fatal("removed for another bot")
			}
			f.HandleNotice(f.net, "bot", notice)
			if v := f.get(id); v.Status != "failed" || v.Retries != 0 {
				t.Fatal(v)
			}
			if f.indexed("Bot", 5) || !f.indexed("Bot", 4) || !f.indexed("Other", 5) {
				t.Fatal("wrong packs removed")
			}
		})
	}
}

func TestOtherNoticesKeepIndex(t *testing.T) {
	for _, notice := range []string{
		"** All Slots Full, Added you to the main queue for pack 5 in position 3", "Queue full, try again later", "You are banned",
		"Request throttled, please wait 30 seconds", "** Closing Connection: DCC Timeout (180 Sec Timeout)", "Unknown command",
		"Pack #5 not found in queue", "Pack #4 does not exist", "You already requested that pack",
	} {
		t.Run(notice, func(t *testing.T) {
			f, _ := ready(t)
			f.announce("Bot", 4, 5)
			f.add(5)
			f.HandleNotice(f.net, "Bot", notice)
			f.expire()
			if !f.indexed("Bot", 5) || !f.indexed("Bot", 4) {
				t.Fatal("removed")
			}
		})
	}
}

func TestMissingPackAmongSeveral(t *testing.T) {
	f, _ := ready(t)
	f.settings(map[string]any{"maxPerBot": 2})
	f.announce("Bot", 4, 5)
	first, second := f.add(4).ID, f.add(5).ID
	f.reach(second, "requesting")
	f.HandleNotice(f.net, "Bot", "Pack #5 does not exist")
	if f.get(first).Status != "requesting" || f.get(second).Status != "failed" || !f.indexed("Bot", 4) || f.indexed("Bot", 5) {
		t.Fatal(f.Transfers())
	}
	_, err := f.Retry(second)
	check(t, err)
	f.reach(second, "requesting")
	f.announce("Bot", 5)
	f.HandleNotice(f.net, "Bot", "Invalid Pack Number") // Nobody knows which one.
	if !f.indexed("Bot", 4) || !f.indexed("Bot", 5) {
		t.Fatal("guessed")
	}
}
