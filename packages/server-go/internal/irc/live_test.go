package irc

import (
	"bufio"
	"crypto/tls"
	"encoding/base64"
	"fmt"
	"net"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"webircchat/internal/config"
	"webircchat/internal/debuglog"
	"webircchat/internal/models"
	"webircchat/internal/yamlstore"
)

type server struct {
	*testing.T
	*Store
	*fake
	id       string
	listener *net.TCPListener
	tls      *tls.Config
	files    *yamlstore.Store
	conn     net.Conn
	in       *bufio.Scanner
}

func mock(t *testing.T, opts map[string]any, h Hooks) *server {
	t.Helper()
	s, d, f, id := setup(t, false)
	l, err := net.ListenTCP("tcp", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	check(t, err)
	t.Cleanup(func() { l.Close() })
	files, err := yamlstore.Open(t.TempDir(), "../../../..")
	check(t, err)
	m := &server{T: t, Store: s, fake: f, id: id, listener: l, files: files}
	fields := map[string]any{"host": "127.0.0.1", "port": l.Addr().(*net.TCPAddr).Port, "username": "user", "realname": "Display Name", "performCommands": []string{}}
	for k, v := range opts {
		fields[k] = v
	}
	if fields["tls"] == true {
		sample := httptest.NewTLSServer(nil)
		m.tls = &tls.Config{Certificates: sample.TLS.Certificates}
		sample.Close()
	}
	patch, err := config.Fields(fields)
	check(t, err)
	_, err = d.SaveNetwork(id, patch)
	check(t, err)
	check(t, s.Start(files, h))
	return m
}

func (m *server) accept() {
	m.Helper()
	check(m.T, m.listener.SetDeadline(time.Now().Add(4*time.Second)))
	conn, err := m.listener.Accept()
	check(m.T, err)
	if m.tls != nil {
		conn = tls.Server(conn, m.tls)
	}
	m.Cleanup(func() { conn.Close() })
	m.conn, m.in = conn, bufio.NewScanner(conn)
}
func (m *server) connect() {
	m.Helper()
	check(m.T, m.Store.Connect(m.id))
	m.accept()
}
func (m *server) read() string {
	m.Helper()
	check(m.T, m.conn.SetReadDeadline(time.Now().Add(4*time.Second)))
	if !m.in.Scan() {
		m.Fatalf("socket closed: %v", m.in.Err())
	}
	return m.in.Text()
}
func (m *server) expect(lines ...string) {
	m.Helper()
	for _, want := range lines {
		if got := m.read(); got != want {
			m.Fatalf("got %q want %q", got, want)
		}
	}
}
func (m *server) send(lines ...string) {
	m.Helper()
	_, err := fmt.Fprint(m.conn, strings.Join(lines, "\r\n")+"\r\n")
	check(m.T, err)
}

// A PONG is a barrier for all previous inbound messages on this socket.
func (m *server) sync(lines ...string) {
	m.Helper()
	m.send(append(lines, "PING :sync")...)
	m.expect("PONG :sync")
}
func (m *server) state() models.NetworkState {
	s, err := m.State(m.id)
	check(m.T, err)
	return s
}
func (m *server) wait(until func() bool) {
	m.Helper()
	for deadline := time.Now().Add(4 * time.Second); time.Now().Before(deadline); {
		if until() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	m.Fatalf("timeout: %+v", m.state())
}

const userLine = "USER user 0 * :Display Name"
const welcome = ":irc.test 001 me :Welcome"

func TestLiveMissingMOTDDoesNotAlert(t *testing.T) {
	m := mock(t, map[string]any{}, Hooks{})
	m.connect()
	m.expect("NICK me", userLine)
	m.sync(welcome, ":irc.test 422 me :MOTD File is missing")
	alerts, err := m.db.ActiveAlerts()
	check(t, err)
	if len(alerts) != 0 {
		t.Fatalf("unexpected alerts after ERR_NOMOTD: %+v", alerts)
	}
}

func TestLiveTLSAndSASL(t *testing.T) {
	m := mock(t, map[string]any{"tls": true, "rejectUnauthorized": false, "saslEnabled": true, "saslUseNickServ": true, "password": "server", "autoJoin": []string{"#a", "#A"}, "performCommands": []string{"/msg NickServ IDENTIFY skip", "MODE me +i"}}, Hooks{})
	_, err := m.db.UpdateSettings(patch(t, `{"defaultNickServPassword":"saved"}`))
	check(t, err)
	m.connect()
	m.expect("CAP LS 302", "PASS server", "NICK me", userLine)
	m.send(":irc.test CAP * LS * :sasl=EXTERNAL,PLAIN", ":irc.test CAP * LS :multi-prefix")
	m.expect("CAP REQ :sasl")
	m.send(":irc.test CAP * ACK :sasl")
	m.expect("AUTHENTICATE PLAIN")
	m.send("AUTHENTICATE +")
	m.expect("AUTHENTICATE " + base64.StdEncoding.EncodeToString([]byte("me\x00me\x00saved")))
	m.send(":irc.test 900 me me!u@host me :Logged in", ":irc.test 903 me :Success", welcome)
	m.expect("CAP END", "MODE me +i", "JOIN #a")
	m.sync()
	if s := m.state(); !s.Identified || s.Status != Connected || s.ConnectedAt == 0 {
		t.Fatal(s)
	}
	check(t, m.Store.Disconnect(m.id))
	if m.state().Status != Disconnected {
		t.Fatal(m.state())
	}
}

func TestLiveTLSVerification(t *testing.T) {
	m := mock(t, map[string]any{"tls": true, "rejectUnauthorized": true}, Hooks{})
	m.connect()
	if err := m.conn.(*tls.Conn).Handshake(); err == nil {
		t.Fatal("untrusted certificate accepted")
	}
	m.wait(func() bool {
		a, _ := m.db.ActiveAlerts()
		return len(a) == 1 && a[0].Title == "TLS certificate error"
	})
	check(t, m.Store.Disconnect(m.id))
}

func TestLiveSASLFallback(t *testing.T) {
	for _, scenario := range []string{"absent", "rejected", "failed"} {
		t.Run(scenario, func(t *testing.T) {
			m := mock(t, map[string]any{"saslEnabled": true, "saslUsername": "bob", "saslPassword": "pass", "saslUseNickServ": false}, Hooks{})
			m.connect()
			m.expect("CAP LS 302", "NICK me", userLine)
			if scenario == "absent" {
				m.send(":irc.test CAP * LS :sasl=EXTERNAL")
			} else {
				m.send(":irc.test CAP * LS :sasl")
				m.expect("CAP REQ :sasl")
				if scenario == "failed" {
					m.send(":irc.test CAP * ACK :sasl", "AUTHENTICATE +")
					m.expect("AUTHENTICATE PLAIN", "AUTHENTICATE "+base64.StdEncoding.EncodeToString([]byte("bob\x00bob\x00pass")))
					m.send(":irc.test 904 me :failed")
				} else {
					m.send(":irc.test CAP * NAK :sasl")
				}
			}
			m.expect("CAP END")
			m.sync(welcome)
			if s := m.state(); s.Status != Connected || s.Identified {
				t.Fatal(s)
			}
		})
	}
}

func TestLiveNamesMessagesAndPacks(t *testing.T) {
	m := mock(t, map[string]any{"autoJoin": []string{"#room"}}, Hooks{})
	m.transport.(*engine).grace = 300 * time.Millisecond
	m.connect()
	m.expect("NICK me", userLine)
	m.send(welcome)
	m.expect("JOIN #room")
	m.sync(":irc.test 005 me PREFIX=(qaohv)~&@%+ CHANMODES=beI,k,l,imnpst :supported", ":me!u@host JOIN :#room", ":irc.test 332 me #room :old topic", ":irc.test 353 me = #room :~Owner &Admin @+Bot", ":irc.test 353 me = #room :%Half +Voice me", ":irc.test 366 me #room :end")
	b := buffer(t, m.Store, m.id, "#room")
	if !b.Joined || b.Topic != "old topic" || len(b.Users) != 6 {
		t.Fatal(b)
	}
	for i, p := range []string{"~", "&", "@", "%", "+", ""} {
		if b.Users[i].Prefix != p {
			t.Fatal(b.Users)
		}
	}
	m.sync(":alice!u@h TOPIC #room :new topic", ":alice!u@h MODE #room +k-o+v key Bot Half",
		":Bot!u@h PRIVMSG #room :#42 4x [1.5G] hello-me.zip",
		":Bot!u@h PRIVMSG #room :** me is welcome here **",
		":Bob!u@h NOTICE #room :me notice",
		":Bob!u@h PRIVMSG #room :\x01ACTION waves\x01",
		":Bob!u@h PRIVMSG #room :hi ME")
	b = buffer(t, m.Store, m.id, "#room")
	if b.Topic != "new topic" || b.Users[2].Prefix != "+" || !slices.Equal(b.Users[3].Modes, []string{"h", "v"}) || b.Unread != 5 || b.Mentions != 1 || b.AnnounceUnread != 2 {
		t.Fatal(b)
	}
	history, err := m.History(m.id, "#room", 1<<50, 100)
	check(t, err)
	if len(history) != 8 || history[3].IsMention || history[4].IsMention || history[6].Type != "action" || !history[7].IsMention {
		t.Fatal(history)
	}
	found, err := m.db.Search("hello-me")
	check(t, err)
	if len(found) != 1 || !m.BotPresent(m.id, found[0].Bot, found[0].Channel) {
		t.Fatal(found)
	}
	m.sync(":Bot!u@h PART #room :back soon")
	if m.BotPresent(m.id, "bot", "#ROOM") {
		t.Fatal("departed bot visible")
	}
	m.sync(":Bot!u@h JOIN #room", ":Voice!u@h NICK Voice2", ":Owner!u@h KICK #room Half :bye")
	if !m.BotPresent(m.id, "bot", "") || !m.BotPresent(m.id, "voice2", "#room") || m.BotPresent(m.id, "half", "#room") {
		t.Fatal(m.state())
	}
	m.sync(":Bot!u@h QUIT :gone")
	m.wait(func() bool { count, err := m.db.PackCount(); check(t, err); return count == 0 })
	found, err = m.db.Search("hello-me")
	check(t, err)
	if len(found) != 0 {
		t.Fatal(found)
	}
	m.sync(":me!u@h NICK new", ":Owner!u@h KICK #room new :bye")
	if m.state().Nick != "new" || m.Ready(m.id, "#room") {
		t.Fatal(m.state())
	}
}

func TestLiveCTCPVersionLogsToStatus(t *testing.T) {
	m := mock(t, nil, Hooks{})
	m.connect()
	m.expect("NICK me", userLine)
	m.send(welcome, ":py-ctcp!u@h PRIVMSG me :\x01VERSION\x01")
	m.expect("NOTICE py-ctcp :\x01VERSION " + models.DefaultCTCPVersion + "\x01")
	m.sync()

	for _, buffer := range m.state().Buffers {
		if strings.EqualFold(buffer.Target, "py-ctcp") {
			t.Fatal("CTCP VERSION opened a private buffer")
		}
	}
	history, err := m.History(m.id, models.Status, 1<<50, 100)
	check(t, err)
	for _, msg := range history {
		if msg.Type == "ctcp" && msg.FromNick == "py-ctcp" && msg.Text == "VERSION" {
			return
		}
	}
	t.Fatalf("missing CTCP VERSION in status history: %+v", history)
}

func TestLiveCTCPAndDCC(t *testing.T) {
	offers := make(chan string, 4)
	m := mock(t, nil, Hooks{DCC: func(id, nick, text string) { offers <- id + " " + nick + " " + text }})
	m.connect()
	m.expect("NICK me", userLine)
	m.send(welcome, ":bot!u@h PRIVMSG me :\x01VERSION\x01")
	m.expect("NOTICE bot :\x01VERSION " + models.DefaultCTCPVersion + "\x01")
	_, err := m.db.UpdateSettings(patch(t, `{"ctcpVersion":" Client 42 "}`))
	check(t, err)
	m.send(":bot!u@h PRIVMSG me :\x01VERSION\x01", ":bot!u@h PRIVMSG me :\x01PING 123\x01")
	m.expect("NOTICE bot :\x01VERSION Client 42\x01", "NOTICE bot :\x01PING 123\x01")
	_, err = m.db.UpdateSettings(patch(t, `{"ctcpVersion":" "}`))
	check(t, err)
	m.send(":bot!u@h PRIVMSG me :\x01VERSION\x01")
	m.expect("NOTICE bot :\x01VERSION " + models.DefaultCTCPVersion + "\x01")
	for _, text := range []string{"DCC SEND f 123 456 789", "DCC SSEND f 123 456 789", "DCC ACCEPT f 456 12"} {
		m.sync(":bot!u@h PRIVMSG #room :\x01"+text+"\x01", ":bot!u@h PRIVMSG me :\x01"+text+"\x01")
		if len(offers) != 1 || <-offers != m.id+" bot "+text {
			t.Fatal(text)
		}
	}
}

func TestLiveNickServ(t *testing.T) {
	m := mock(t, map[string]any{"autoJoin": []string{"#room"}, "performCommands": []string{"/msg NickServ IDENTIFY hunter22"}}, Hooks{})
	m.connect()
	m.expect("NICK me", userLine)
	m.send(welcome)
	m.expect("PRIVMSG NickServ :IDENTIFY hunter22")
	const notice = ":NickServ!s@service NOTICE me :"
	m.sync(notice+"Nickname me is now registered. Check your email.", ":irc.test MODE me +r", ":me!u@h ACCOUNT me", notice+"Your password is hunter22")
	if m.state().Identified {
		t.Fatal(m.state())
	}
	check(t, m.Send(m.id, "NickServ", "VERIFY REGISTER me 1234"))
	m.expect("PRIVMSG NickServ :VERIFY REGISTER me 1234")
	m.send(notice + "Nickname me is now registered")
	m.expect("JOIN #room")
	if !m.state().Identified {
		t.Fatal(m.state())
	}
	m.sync(notice+"Email confirmation required", ":irc.test MODE me +r", ":irc.test 477 me #locked :Registration required")
	if m.state().Identified {
		t.Fatal(m.state())
	}
	history, err := m.History(m.id, "NickServ", 1<<50, 100)
	check(t, err)
	events, _ := m.take()
	if !strings.Contains(strings.Join(events, " "), "nickserv_prompt") || strings.Contains(fmt.Sprint(history, events), "hunter22") || strings.Contains(fmt.Sprint(history), "1234") {
		t.Fatal(history, events)
	}
	m.sync(notice + "Your account has been verified")
	if !m.state().Identified {
		t.Fatal(m.state())
	}
}

func TestLiveNickFallbackAndBan(t *testing.T) {
	m := mock(t, map[string]any{"altNick": "other"}, Hooks{})
	m.connect()
	m.expect("NICK me", userLine)
	m.send(":irc.test 433 * me :in use")
	m.expect("NICK other")
	m.send(":irc.test 432 * other :bad nickname")
	next := m.read()
	if !regexp.MustCompile(`^NICK other[0-9]{2}$`).MatchString(next) {
		t.Fatal(next)
	}
	m.send(":irc.test 432 * other :Q-Lined")
	m.wait(func() bool { return m.state().Status == Disconnected })
	a, err := m.db.ActiveAlerts()
	check(t, err)
	if !strings.Contains(fmt.Sprint(a), "Auto-reconnect paused") {
		t.Fatal(a)
	}
	m.connect()
	m.expect("NICK me", userLine)
	m.send(welcome, "ERROR :Closing Link: Excess Flood")
	m.wait(func() bool { return m.state().Status == Disconnected })
	a, err = m.db.ActiveAlerts()
	check(t, err)
	if len(a) != 1 || !strings.Contains(a[0].Message, "Excess Flood") {
		t.Fatal(a)
	}
	if connected, known, _ := m.session.Get(m.id); connected || !known {
		t.Fatal("ban not persisted")
	}
}

func TestLiveDisconnectStorm(t *testing.T) {
	m := mock(t, nil, Hooks{})
	m.transport.(*engine).retry = 10 * time.Millisecond
	m.connect()
	for i := range 4 {
		if i > 0 {
			m.accept()
		}
		m.expect("NICK me", userLine)
		check(t, m.conn.Close())
	}
	m.wait(func() bool { return m.state().Status == Disconnected })
	a, err := m.db.ActiveAlerts()
	check(t, err)
	if len(a) != 1 || !strings.Contains(a[0].Message, "4 disconnects") {
		t.Fatal(a)
	}
	if connected, known, _ := m.session.Get(m.id); connected || !known {
		t.Fatal("pause not persisted")
	}
}

func TestLiveFailedDialsKeepRetrying(t *testing.T) {
	m := mock(t, nil, Hooks{})
	e := m.transport.(*engine)
	e.retry, e.retryMax = 10*time.Millisecond, 80*time.Millisecond
	m.connect()
	m.expect("NICK me", userLine)
	m.sync(welcome)
	// Drop one established connection, then refuse every dial. The recent drop
	// must neither count the failures nor keep resetting their backoff.
	addr := m.listener.Addr().(*net.TCPAddr)
	check(t, m.listener.Close())
	check(t, m.conn.Close())
	var failed []models.Message
	m.wait(func() bool {
		history, err := m.History(m.id, models.Status, 1<<50, 100)
		check(t, err)
		failed = slices.DeleteFunc(history, func(msg models.Message) bool {
			return !strings.Contains(msg.Text, "connection refused")
		})
		// Without the cap, this many doublings would outlast the wait.
		return len(failed) >= 12
	})
	// The drop waits 10 ms, so failures wait 20, 40, then 80 ms each.
	for i, least := range []int64{20, 40, 80, 80, 80, 80} {
		// Allow for timestamps rounded to milliseconds.
		if gap := failed[i+1].Timestamp - failed[i].Timestamp; gap < least-1 {
			t.Fatalf("retry %d came after %d ms, want at least %d", i+1, gap, least)
		}
	}
	if s := m.state(); s.Status == Disconnected {
		t.Fatal(s)
	}
	if connected, known, _ := m.session.Get(m.id); !connected || !known {
		t.Fatal("failed dials paused auto-reconnect")
	}
	l, err := net.ListenTCP("tcp", addr)
	check(t, err)
	t.Cleanup(func() { l.Close() })
	m.listener = l
	m.accept()
	m.expect("NICK me", userLine)
	m.sync(welcome)
	if s := m.state(); s.Status != Connected {
		t.Fatal(s)
	}
}

func TestLiveSessionRestart(t *testing.T) {
	m := mock(t, nil, Hooks{})
	m.connect()
	m.expect("NICK me", userLine)
	m.sync(welcome, ":me!a@b JOIN #room", ":me!a@b JOIN #other", ":me!a@b PART #other")
	check(t, m.Close())
	next := New(m.db, m.alerts, m.fake.push, nil)
	defer next.Close()
	check(t, next.Start(m.files, Hooks{}))
	m.accept()
	m.expect("NICK me", userLine)
	m.send(welcome)
	m.expect("JOIN #room")
	m.sync(":me!a@b JOIN #room")
	check(t, next.Reset())
	if _, err := os.Stat(filepath.Join(m.files.Dir, "session.yml")); !os.IsNotExist(err) {
		t.Fatal(err)
	}
}

func TestLiveList(t *testing.T) {
	m := mock(t, nil, Hooks{})
	m.connect()
	m.expect("NICK me", userLine)
	m.sync(welcome)
	for _, line := range []string{":irc.test 263 me LIST :please wait 10 seconds", ":irc.test NOTICE me :You must be connected for 60 seconds"} {
		check(t, m.Send(m.id, models.Status, "/list"))
		m.expect("LIST")
		m.sync(line)
		events, _ := m.take()
		if !strings.Contains(fmt.Sprint(events), `"status":"cooldown"`) || !strings.Contains(fmt.Sprint(events), "retryAt") {
			t.Fatal(events)
		}
	}
	check(t, m.Send(m.id, models.Status, "/list"))
	m.expect("LIST")
	m.sync(":irc.test 321 me Channel :Users", ":irc.test 322 me #a 2 :second", ":irc.test 322 me #b 9 :first", ":irc.test 323 me :end")
	events, _ := m.take()
	text := fmt.Sprint(events)
	if !strings.Contains(text, `"status":"done"`) || strings.Index(text, "#b") >= strings.Index(text, "#a") {
		t.Fatal(events)
	}
}

func TestLiveQueueRestoreAndCleanup(t *testing.T) {
	m := mock(t, nil, Hooks{})
	check(t, m.Close())
	next := New(m.db, m.alerts, m.fake.push, nil)
	defer next.Close()
	hooks := Hooks{Transfers: func() []models.Transfer {
		return []models.Transfer{
			{NetworkID: m.id, Status: "queued", Channel: "#queue"},
			{NetworkID: m.id, Status: "paused", Channel: "#paused"},
		}
	}}
	check(t, next.Start(m.files, hooks))
	m.accept()
	m.expect("NICK me", userLine)
	m.send(welcome)
	m.expect("JOIN #queue")
	m.sync(":bot!u@host PRIVMSG me :starting")
	expect := func(hidden bool, unread int) {
		t.Helper()
		if b := buffer(t, next, m.id, "bot"); b.Unread != unread || m.files.UI.IsHidden(m.id, "Bot") != hidden {
			t.Fatal(hidden, b)
		}
	}
	expect(false, 1)
	next.OnTransferCompleted(m.id, "Bot")
	expect(true, 0)
	// A late notice is saved without a count that nobody could see.
	m.sync(":bot!u@host NOTICE me :** \x02Transfer\x02 Completed (1 MB)")
	expect(true, 0)
	history, err := next.History(m.id, "bot", 1<<50, 100)
	check(t, err)
	if len(history) != 2 || !strings.Contains(history[1].Text, "Completed") {
		t.Fatal(history)
	}
	m.sync(":bot!u@host NOTICE me :** Closing Connection: Transfer failed")
	expect(true, 1)
	next.OnTransferStarted(m.id, "BOT")
	expect(false, 1)
	m.sync(":bot!u@host NOTICE me :** Transfer Completed")
	expect(false, 2)
	_, err = m.files.UI.Update(patch(t, `{"keepUnread":["`+m.id+`/bOt"]}`))
	check(t, err)
	next.OnTransferCompleted(m.id, "Bot")
	expect(false, 2)
	for _, target := range []string{models.Status, "#queue", "&local", "NickServ", ""} {
		next.OnTransferCompleted(m.id, target)
	}
	if v, _ := m.files.UI.Get(); len(v.Hidden) != 0 {
		t.Fatal(v.Hidden)
	}
	check(t, next.Disconnect(m.id))
	check(t, next.Close())
	restart := New(m.db, m.alerts, m.fake.push, nil)
	defer restart.Close()
	check(t, restart.Start(m.files, hooks))
	if state, err := restart.State(m.id); err != nil || state.Status != Disconnected {
		t.Fatal(state, err)
	}
}

func TestLiveReconnectRejoins(t *testing.T) {
	m := mock(t, nil, Hooks{})
	m.transport.(*engine).retry = 10 * time.Millisecond
	m.connect()
	m.expect("NICK me", userLine)
	m.sync(welcome, ":me!u@h JOIN #chat")
	check(t, m.conn.Close())
	m.accept()
	m.expect("NICK me", userLine)
	m.send(welcome)
	m.expect("JOIN #chat")
	m.sync(":me!u@h JOIN #chat", ":irc.test 474 me #chat :Banned from channel")
	if !m.Ready(m.id, "") || m.Ready(m.id, "#chat") {
		t.Fatal(m.state())
	}
	if _, _, channels := m.session.Get(m.id); len(channels) != 0 {
		t.Fatal(channels)
	}
}

func TestLiveShutdownDuringHandshake(t *testing.T) {
	m := mock(t, map[string]any{"tls": true}, Hooks{})
	m.connect()
	// Leave the server handshake unread. Close must interrupt the TLS dial.
	done := make(chan error, 1)
	go func() { done <- m.Close() }()
	select {
	case err := <-done:
		check(t, err)
	case <-time.After(2 * time.Second):
		t.Fatal("shutdown blocked on TLS handshake")
	}
	if err := m.Store.Connect(m.id); err == nil {
		t.Fatal("connected after close")
	}
}

func TestLiveNickServOverlay(t *testing.T) {
	m := mock(t, nil, Hooks{})
	m.connect()
	m.expect("NICK me", userLine)
	m.sync(welcome)
	_, err := m.db.UpdateSettings(patch(t, `{"debugShowPasswords":true}`))
	check(t, err)
	check(t, m.Send(m.id, models.Status, "/msg NickServ IDENTIFY tempSecret"))
	m.expect("PRIVMSG NickServ :IDENTIFY tempSecret")
	m.sync(":NickServ!s@host NOTICE me :Your password is tempSecret")
	messages, err := m.History(m.id, "NickServ", 1<<50, 100)
	check(t, err)
	stored, err := m.db.History(m.id, "NickServ", 1<<50, 100)
	check(t, err)
	if len(messages) != 2 || !strings.Contains(messages[0].Text, "tempSecret") || !strings.Contains(messages[1].Text, "tempSecret") || strings.Contains(fmt.Sprint(stored), "tempSecret") {
		t.Fatal(messages, stored)
	}
	m.take()
	_, err = m.db.UpdateSettings(patch(t, `{"debugShowPasswords":false}`))
	check(t, err)
	m.ScrubDebugOverlay()
	events, _ := m.take()
	if !strings.Contains(fmt.Sprint(events), "messages_masked") || strings.Contains(fmt.Sprint(events), "tempSecret") {
		t.Fatal(events)
	}
}

func TestLiveDebugTrace(t *testing.T) {
	m := mock(t, nil, Hooks{})
	m.Debug = debuglog.New(t.TempDir(), 0, nil)
	check(t, m.Debug.SetEnabled(true, ""))
	_, err := m.db.UpdateSettings(patch(t, `{"debugShowPasswords":true,"defaultNickServPassword":"hidden"}`))
	check(t, err)
	m.connect()
	m.expect("NICK me", userLine)
	m.sync(welcome, ":bot!b@h PRIVMSG me :private reply hidden", ":bot!b@h NOTICE #room :excluded", ":bot!b@h PRIVMSG &local :excluded", ":bot!b@h PRIVMSG @#ops :excluded")
	check(t, m.Say(m.id, "NickServ", "IDENTIFY sensitive"))
	check(t, m.Say(m.id, "#room", "excluded"))
	check(t, m.Say(m.id, "bot", "xdcc send #7"))
	m.expect("PRIVMSG NickServ :IDENTIFY sensitive", "PRIVMSG #room :excluded", "PRIVMSG bot :xdcc send #7")
	check(t, m.Debug.Close())
	data, err := os.ReadFile(m.Debug.Path())
	check(t, err)
	for _, want := range []string{"[IRC->OUT]", "[IRC<-IN ]", "private reply ********", "IDENTIFY ********", "xdcc send #7"} {
		if !strings.Contains(string(data), want) {
			t.Error(string(data))
		}
	}
	for _, bad := range []string{"excluded", "sensitive", "hidden"} {
		if strings.Contains(string(data), bad) {
			t.Error(string(data))
		}
	}
}

func TestDepartedBotLosesPacksInSteps(t *testing.T) {
	defer func(step int) { dropStep = step }(dropStep)
	dropStep = 10
	m := mock(t, map[string]any{"autoJoin": []string{"#room"}}, Hooks{})
	if grace := m.transport.(*engine).grace; grace != 10*time.Minute {
		t.Fatal(grace)
	}
	m.transport.(*engine).grace = 0
	m.index("#room", "Bot", 1, slices.Repeat([]string{"file.zip"}, 45)...)
	m.connect()
	m.expect("NICK me", userLine)
	m.send(welcome)
	m.expect("JOIN #room")
	m.sync(m.enter("#room", "Bot")...)
	count := func() int { n, err := m.db.PackCount(); check(t, err); return n }
	m.sync(":Bot!u@h QUIT :gone")
	if m.BotPresent(m.id, "Bot", "#room") {
		t.Fatal("packs of a departed bot are visible")
	}
	m.wait(func() bool { return count() < 45 })
	if left := count(); left%10 != 5 || left < 15 {
		t.Fatal(left)
	}
	// A bot that returns keeps the rest.
	m.sync(":Bot!u@h JOIN #room")
	left := count()
	time.Sleep(1200 * time.Millisecond)
	if left == 0 || count() != left {
		t.Fatal(left, count())
	}
	m.sync(":Bot!u@h PART #room")
	m.wait(func() bool { return count() < left })
	for deadline := time.Now().Add(8 * time.Second); count() > 0; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal(count())
		}
	}
}
