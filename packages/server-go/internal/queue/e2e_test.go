package queue_test

import (
	"bufio"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"webircchat/internal/alerts"
	"webircchat/internal/config"
	"webircchat/internal/db"
	"webircchat/internal/dcc"
	"webircchat/internal/irc"
	"webircchat/internal/models"
	"webircchat/internal/queue"
	"webircchat/internal/yamlstore"
)

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// ircd accepts one client and lets the test answer its lines.
type ircd struct {
	mu   sync.Mutex
	conn net.Conn
	seen []string
}

func (s *ircd) send(lines ...string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fmt.Fprint(s.conn, strings.Join(lines, "\r\n")+"\r\n")
}

func (s *ircd) saw(line string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, v := range s.seen {
		if v == line {
			return true
		}
	}
	return false
}

func serve(t *testing.T, answer func(s *ircd, line string)) (port int, s *ircd) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	check(t, err)
	t.Cleanup(func() { l.Close() })
	s = &ircd{}
	go func() {
		conn, err := l.Accept()
		if err != nil {
			return
		}
		s.mu.Lock()
		s.conn = conn
		s.mu.Unlock()
		for scanner := bufio.NewScanner(conn); scanner.Scan(); {
			line := scanner.Text()
			s.mu.Lock()
			s.seen = append(s.seen, line)
			s.mu.Unlock()
			if strings.HasPrefix(line, "USER ") {
				s.send(":irc.test 001 Me :Welcome")
			}
			if ch, ok := strings.CutPrefix(line, "JOIN "); ok {
				s.send(":Me!u@h JOIN "+ch, ":irc.test 353 Me = "+ch+" :Me SakuraBot", ":irc.test 366 Me "+ch+" :End")
			}
			answer(s, line)
		}
	}()
	return l.Addr().(*net.TCPAddr).Port, s
}

// TestOverIRC covers the wiring of main.go: a request over a live connection, an
// SSEND fallback, a resumed download, and closing the bot's chat at the end.
func TestOverIRC(t *testing.T) {
	bot, err := net.Listen("tcp", "127.0.0.1:0")
	check(t, err)
	defer bot.Close()
	dccPort := bot.Addr().(*net.TCPAddr).Port
	from := ":SakuraBot!bot@host "
	port, server := serve(t, func(s *ircd, line string) {
		switch line {
		case "PRIVMSG SakuraBot :xdcc ssend #1":
			s.send(from + "NOTICE Me :** Unknown command")
		case "PRIVMSG SakuraBot :xdcc send #1":
			s.send(from+"NOTICE Me :** All Slots Full, Added you to the main queue in position 2",
				from+"NOTICE Me :** Sending you pack #1 (\"an episode.mkv\")",
				fmt.Sprintf(from+"PRIVMSG Me :\x01DCC SEND \"an episode.mkv\" 2130706433 %d 11\x01", dccPort))
		case fmt.Sprintf("PRIVMSG SakuraBot :\x01DCC RESUME \"an episode.mkv\" %d 6\x01", dccPort):
			s.send(fmt.Sprintf(from+"PRIVMSG Me :\x01DCC ACCEPT \"an episode.mkv\" %d 6\x01", dccPort))
		}
	})

	c, err := config.Load()
	check(t, err)
	root := t.TempDir()
	c.ConfigDir, c.DownloadDir, c.IncompleteDir = filepath.Join(root, "config"), filepath.Join(root, "downloads"), filepath.Join(root, "incomplete")
	check(t, os.MkdirAll(c.ConfigDir, 0755))
	check(t, os.MkdirAll(c.IncompleteDir, 0755))
	check(t, os.WriteFile(filepath.Join(c.IncompleteDir, "an episode.mkv"), []byte("hello "), 0644))
	d, err := db.Open(c)
	check(t, err)
	defer d.Close()
	files, err := yamlstore.Open(c.ConfigDir, "../../../..")
	check(t, err)
	var updates atomic.Int32
	files.UI.OnChange(func(models.UiPrefs) { updates.Add(1) })
	push := func(string, any) {}
	a := alerts.New(d, push)
	defer a.Close()
	chat := irc.New(d, a, push, nil)
	defer chat.Close()
	q, err := queue.New(d, files, chat, a, push, dcc.New(c.DownloadDir, c.IncompleteDir))
	check(t, err)
	defer q.Close()
	q.ChatCloseDelay = 300 * time.Millisecond
	chat.Request = q.Request
	check(t, chat.Start(files, irc.Hooks{Transfers: q.Transfers, Tick: q.Tick, DCC: q.HandleDCC, Notice: q.HandleNotice}))
	patch, err := config.Fields(map[string]any{"host": "127.0.0.1", "port": port, "nick": "Me"})
	check(t, err)
	n, err := d.SaveNetwork("", patch)
	check(t, err)

	// Connecting, joining and requesting all follow from one call.
	items, err := q.Import("/msg SakuraBot xdcc ssend #1", queue.Request{NetworkID: n.ID, Channel: "#anime"})
	check(t, err)
	until := func(what string, ok func() bool) {
		t.Helper()
		for deadline := time.Now().Add(10 * time.Second); !ok(); time.Sleep(2 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("timeout: %s %+v", what, q.Transfers())
			}
		}
	}
	unread := func() int {
		t.Helper()
		state, err := chat.State(n.ID)
		check(t, err)
		for _, b := range state.Buffers {
			if b.Target == "SakuraBot" {
				return b.Unread
			}
		}
		t.Fatal("no bot chat")
		return 0
	}
	hidden := func() bool { return files.UI.IsHidden(n.ID, "SakuraBot") }
	peer, err := bot.Accept()
	check(t, err)
	defer peer.Close()
	if !server.saw("JOIN #anime") || unread() == 0 || hidden() {
		t.Fatal("bot chat missing during the download")
	}
	_, err = peer.Write([]byte("world"))
	check(t, err)
	var v models.Transfer
	until("completed", func() bool {
		v, err = q.Transfer(items[0].ID)
		check(t, err)
		return v.Status == "completed"
	})
	data, err := os.ReadFile(*v.LocalPath)
	check(t, err)
	if string(data) != "hello world" || filepath.Base(*v.LocalPath) != "an episode.mkv" {
		t.Fatal(v, string(data))
	}
	server.send(from + "NOTICE Me :** Transfer Completed")
	until("closed chat", func() bool { return hidden() && unread() == 0 })
	server.send(from+"NOTICE Me :** Transfer Completed", "PING :sync")
	until("notice", func() bool { return server.saw("PONG :sync") })
	if !hidden() || unread() != 0 || updates.Load() != 1 {
		t.Fatal("a trailing notice reopened the bot chat")
	}
	history, err := chat.History(n.ID, "SakuraBot", 1<<53-1, 100)
	check(t, err)
	if len(history) != 7 {
		t.Fatal("history must keep every bot message", history)
	}
}
