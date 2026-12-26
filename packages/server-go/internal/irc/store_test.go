package irc

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"webircchat/internal/alerts"
	"webircchat/internal/config"
	"webircchat/internal/db"
	"webircchat/internal/models"
)

type fake struct {
	mu     sync.Mutex
	events []string
	lines  []string
	fail   error
}

func (f *fake) push(kind string, data any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	text, _ := json.Marshal(data)
	f.events = append(f.events, kind+" "+string(text))
}

func (f *fake) Connect(models.Network) error { return f.fail }
func (f *fake) Disconnect(string)            {}
func (f *fake) Write(_, line string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lines = append(f.lines, line)
	return nil
}

func (f *fake) take() (events, lines []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	events, lines = f.events, f.lines
	f.events, f.lines = nil, nil
	return events, lines
}

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func patch(t *testing.T, text string) config.Patch {
	t.Helper()
	var p config.Patch
	check(t, json.Unmarshal([]byte(text), &p))
	return p
}

func setup(t *testing.T, connected bool) (*Store, *db.DB, *fake, string) {
	t.Helper()
	return setupIn(t, t.TempDir(), connected)
}

func setupIn(t *testing.T, configDir string, connected bool) (*Store, *db.DB, *fake, string) {
	t.Helper()
	c, err := config.Load()
	check(t, err)
	c.ConfigDir = configDir
	d, err := db.Open(c)
	check(t, err)
	n, err := d.SaveNetwork("", patch(t, `{"host":"irc.test","nick":"me","performCommands":["/msg NickServ IDENTIFY hunter22"]}`))
	check(t, err)
	f := &fake{}
	a := alerts.New(d, f.push)
	s := New(d, a, f.push, f)
	s.ChatlogDir = filepath.Join(t.TempDir(), "chatlogs")
	t.Cleanup(func() { s.Close(); a.Close(); d.Close() })
	if connected {
		check(t, s.Connect(n.ID))
		check(t, s.SetStatus(n.ID, Connected))
		f.take()
	}
	return s, d, f, n.ID
}

func buffer(t *testing.T, s *Store, id, target string) models.BufferState {
	t.Helper()
	state, err := s.State(id)
	check(t, err)
	for _, b := range state.Buffers {
		if b.Target == target {
			return b
		}
	}
	t.Fatalf("no buffer %s in %+v", target, state)
	return models.BufferState{}
}

func TestConnectionStates(t *testing.T) {
	s, d, f, id := setup(t, false)
	if _, err := s.State("unknown"); err == nil {
		t.Fatal("unknown network")
	}
	check(t, s.Connect(id))
	check(t, s.Connect(id))
	events, _ := f.take()
	if len(events) != 1 || !strings.Contains(events[0], `"status":"connecting","nick":"me","buffers":[{"target":"*status","topic":"","users":[]`) {
		t.Fatal(events)
	}
	check(t, s.SetStatus(id, Connected))
	check(t, s.SetJoined(id, "#a", true))
	check(t, s.SetUsers(id, "#A", []models.User{{Nick: "Bot", Modes: []string{}}}))
	state, err := s.State(id)
	check(t, err)
	if state.ConnectedAt == 0 || !s.Ready(id, "#A") || !s.Ready(id, "bot") || s.Ready(id, "#b") {
		t.Fatal(state)
	}
	if !s.BotPresent(id, "bot", "#a") || s.BotPresent(id, "gone", "#a") || !s.BotPresent(id, "gone", "#unlisted") {
		t.Fatal("presence")
	}
	check(t, s.Disconnect(id))
	if b := buffer(t, s, id, "#a"); b.Joined || len(b.Users) != 0 || s.Ready(id, "") || !s.BotPresent(id, "gone", "#a") {
		t.Fatal(b)
	}
	_, err = d.SaveNetwork(id, patch(t, `{"nick":"renamed"}`))
	check(t, err)
	if state, _ = s.State(id); state.Nick != "renamed" || state.ConnectedAt != 0 {
		t.Fatal(state)
	}
	f.fail = errors.New("refused")
	check(t, s.Connect(id))
	list, err := d.ActiveAlerts()
	check(t, err)
	if state, _ = s.State(id); state.Status != Disconnected || len(list) != 1 || list[0].Key != "conn:"+id || !strings.Contains(list[0].Message, "refused") {
		t.Fatal(state, list)
	}
}

func TestNoTransport(t *testing.T) {
	_, d, f, id := setup(t, false)
	s := New(d, alerts.New(d, f.push), f.push, nil)
	defer s.Close()
	check(t, s.Connect(id))
	if err := s.Connect("unknown"); err == nil {
		t.Fatal("unknown network")
	}
	if state, _ := s.State(id); state.Status != Disconnected {
		t.Fatal(state)
	}
	if list, _ := d.ActiveAlerts(); len(list) != 1 || list[0].Message != unavailableText {
		t.Fatal(list)
	}
	check(t, s.Disconnect(id))
	check(t, s.Join(id, "#a"))
	for _, text := range []string{"hello", "/join #a", "/me waves", "/raw PING"} {
		if err := s.Send(id, "#a", text); !errors.Is(err, errDisconnected) {
			t.Fatal(text, err)
		}
	}
}

func TestCommands(t *testing.T) {
	s, _, f, id := setup(t, true)
	check(t, s.SetJoined(id, "#a", true))
	f.take()
	for text, want := range map[string]string{
		"hello  world":        "PRIVMSG #a :hello  world",
		"/say /slash":         "PRIVMSG #a :/slash",
		"/me waves":           "PRIVMSG #a :\x01ACTION waves\x01",
		"/msg bob hi there":   "PRIVMSG bob :hi there",
		"/MSG  bob  hi":       "PRIVMSG bob :hi",
		"/query bob hi":       "PRIVMSG bob :hi",
		"/notice bob hi":      "NOTICE bob :hi",
		"/join #b key":        "JOIN #b key",
		"/nick other":         "NICK other",
		"/whois bob":          "WHOIS bob",
		"/list >5":            "LIST >5",
		"/list":               "LIST",
		"/raw PING :x":        "PING :x",
		"/topic new topic":    "TOPIC #a :new topic",
		"/topic #b text":      "TOPIC #b :text",
		"/topic":              "TOPIC #a",
		"/kick bob go away":   "KICK #a bob :go away",
		"/kick #b bob":        "KICK #b bob",
		"/mode +o bob":        "MODE #a +o bob",
		"/mode #b":            "MODE #b",
		"/part #b see you":    "PART #b :see you",
		"/part":               "PART #a",
		"/query newcomer":     "",
		"/clear":              "",
		"/msg NickServ help ": "PRIVMSG NickServ :help ",
	} {
		if err := s.Send(id, "#a", text); err != nil {
			t.Errorf("%q: %v", text, err)
		}
		if _, lines := f.take(); strings.Join(lines, "|") != want {
			t.Errorf("%q: got %q, want %q", text, lines, want)
		}
	}
	for _, text := range []string{"", "/", "/bogus", "/join", "/join a,b", "/msg bob", "/query", "/kick", "/raw", "/xdcc bot", "/xdcc bot x", "a\nb"} {
		if err := s.Send(id, "#a", text); err == nil {
			t.Errorf("accepted %q", text)
		}
	}
	if err := s.Send(id, "bad target", "x"); err == nil {
		t.Error("accepted bad target")
	}
	if err := s.Send("unknown", "#a", "x"); err == nil {
		t.Error("accepted unknown network")
	}
	if _, lines := f.take(); len(lines) != 0 {
		t.Error(lines)
	}
	if b := buffer(t, s, id, "newcomer"); b.Joined {
		t.Error(b)
	}
	if buffer(t, s, id, "#a").Joined {
		t.Error("still joined after /part")
	}
	var got string
	s.Request = func(network, channel, bot string, pack int) error {
		got = fmt.Sprint(network == id, channel, bot, pack)
		return nil
	}
	check(t, s.Send(id, "#a", "/xdcc Bot #12"))
	if got != "true#aBot12" && got != "true #a Bot 12" {
		t.Error(got)
	}
	check(t, s.Send(id, "bob", "/xdcc Bot 3"))
	if strings.Contains(got, "bob") {
		t.Error(got)
	}
}

func TestFilteredHistoryPagination(t *testing.T) {
	s, _, _, id := setup(t, true)
	const target = "#zombie-warez"
	for _, text := range []string{"a", "b", "c", "d"} {
		for range 205 {
			check(t, s.Log(id, target, "notice", "Bot", "250 packs offered"))
		}
		check(t, s.Log(id, target, "privmsg", "alice", text))
	}
	filter := models.HistoryFilter{HideAnnounces: true, HideEvents: true}
	before := int64(1 << 50)
	for _, want := range []string{"cd", "ab", ""} {
		page, err := s.FilteredHistory(id, target, before, 2, filter)
		check(t, err)
		got := ""
		for _, m := range page {
			got += m.Text
		}
		if page == nil || got != want {
			t.Fatalf("before %d: got %#v, want %q", before, page, want)
		}
		if len(page) > 0 {
			before = page[0].ID
		}
	}
	check(t, s.Log(id, "Bot", "notice", "Bot", "250 packs offered"))
	page, err := s.FilteredHistory(id, "Bot", 1<<50, 2, filter)
	check(t, err)
	if len(page) != 1 || page[0].Text != "250 packs offered" {
		t.Fatalf("private bot reply: %+v", page)
	}
}

func TestNukeAnnounceUnreadAndSearch(t *testing.T) {
	s, _, _, id := setup(t, true)
	const rel = "Thieves.Highway.2025.2160p.HDR.WEB.H265-MEE"
	checkSearch := func(want int) {
		t.Helper()
		check(t, s.batch.Flush())
		results, err := s.db.Search("Thieves")
		check(t, err)
		if len(results) != want {
			t.Fatalf("got %v, want %d results", results, want)
		}
	}
	check(t, s.Log(id, "#a", "privmsg", "Bot", "#5 10x [1.5G] "+rel+".mkv"))
	checkSearch(1)
	check(t, s.MarkRead(id, "#a"))
	check(t, s.Log(id, "#a", "privmsg", "[EWG]-LOVE", rel+" has been UN-NUKED! [get.dirfix]"))
	checkSearch(1)
	if b := buffer(t, s, id, "#a"); b.Unread != 1 || b.AnnounceUnread != 1 || b.Mentions != 0 {
		t.Fatalf("%+v", b)
	}
	check(t, s.MarkRead(id, "#a"))
	check(t, s.Log(id, "#a", "privmsg", "[EWG]-LOVE", rel+" has been NUKED! [mislabeled.HDR.2160p_rule.19.4]"))
	checkSearch(0)
	if b := buffer(t, s, id, "#a"); b.Unread != 1 || b.AnnounceUnread != 1 || b.Mentions != 0 {
		t.Fatalf("%+v", b)
	}
}

func TestCountersHistoryAndClear(t *testing.T) {
	s, _, f, id := setup(t, true)
	for _, m := range [][4]string{
		{"#a", "privmsg", "bob", "hello"},
		{"#A", "privmsg", "bob", "hey ME"},
		{"#a", "privmsg", "Bot", "#5 10x [1.5G] me.zip"},
		{"#a", "privmsg", "Bot", "** To request a file, type /msg me xdcc send **"},
		{"#a", "notice", "bob", "me notice"},
		{"#a", "join", "bob", "join"},
		{"#a", "privmsg", "me", "own"},
		{"bob", "privmsg", "bob", "private"},
		{models.Status, "notice", "server", "motd"},
	} {
		check(t, s.Log(id, m[0], m[1], m[2], m[3]))
	}
	history, err := s.History(id, "#a", 1<<50, 100)
	check(t, err)
	if len(history) != 7 || len(history[2].DetectedPacks) != 1 || !history[1].IsMention || history[2].IsMention || history[1].Target != "#a" {
		t.Fatal(history)
	}
	b := buffer(t, s, id, "#a")
	if b.Unread != 5 || b.AnnounceUnread != 2 || b.Mentions != 1 {
		t.Fatalf("%+v", b)
	}
	if b = buffer(t, s, id, "bob"); b.Unread != 1 || b.Mentions != 1 {
		t.Fatalf("%+v", b)
	}
	if b = buffer(t, s, id, models.Status); b.Unread != 0 {
		t.Fatalf("%+v", b)
	}
	events, _ := f.take()
	messages, updates := 0, 0
	for _, e := range events {
		if strings.HasPrefix(e, "message ") {
			messages++
		} else if strings.HasPrefix(e, `channel_update {"networkId":"`+id+`","target"`) {
			updates++
		}
	}
	if messages != 9 || updates == 0 || updates > messages {
		t.Fatal(events)
	}
	check(t, s.MarkRead(id, "#A"))
	if b = buffer(t, s, id, "#a"); b.Unread+b.AnnounceUnread+b.Mentions != 0 {
		t.Fatal(b)
	}
	check(t, s.Log(id, "#a", "privmsg", "bob", "pending"))
	check(t, s.Send(id, "#a", "/clear"))
	if history, _ = s.History(id, "#a", 1<<50, 100); len(history) != 1 || !strings.HasPrefix(history[0].Text, "Chat cleared (exported 6 messages to ") || buffer(t, s, id, "#a").Unread != 0 {
		t.Fatal(history)
	}
	events, _ = f.take()
	if events[len(events)-2] != `cleared {"networkId":"`+id+`","target":"#a"}` || !strings.HasPrefix(events[len(events)-1], "message ") {
		t.Fatal(events)
	}
}

func TestNickServAndDebugOverlay(t *testing.T) {
	s, d, f, id := setup(t, true)
	for _, c := range []struct {
		r            models.NickServRequest
		line, logged string
	}{
		{models.NickServRequest{Action: "register", Email: "a@b.c"}, "REGISTER secret a@b.c", "REGISTER ******** a@b.c"},
		{models.NickServRequest{Action: "identify", Email: "a@b.c"}, "IDENTIFY secret", "IDENTIFY ********"},
		{models.NickServRequest{Action: "verify", Code: "123"}, "VERIFY REGISTER me 123", "VERIFY ********"},
		{models.NickServRequest{Action: "verify", RawCommand: "/msg nickserv CONFIRM 9"}, "CONFIRM 9", "VERIFY ********"},
	} {
		check(t, s.NickServ(id, c.r, "secret"))
		events, lines := f.take()
		if !slices.Equal(lines, []string{"PRIVMSG NickServ :" + c.line}) || !strings.Contains(events[0], `"text":"`+c.logged+`"`) || strings.Contains(strings.Join(events, ""), "secret") {
			t.Fatal(lines, events)
		}
	}
	for _, r := range []models.NickServRequest{{Action: "identify"}, {Action: "verify"}, {Action: "drop"}} {
		if s.NickServ(id, r, "") == nil {
			t.Error(r)
		}
	}
	check(t, s.Send(id, "NickServ", "IDENTIFY topsecret"))
	if events, _ := f.take(); strings.Contains(strings.Join(events, ""), "topsecret") {
		t.Fatal(events)
	}
	_, err := d.UpdateSettings(patch(t, `{"debugShowPasswords":true}`))
	check(t, err)
	check(t, s.Log(id, "NickServ", "notice", "NickServ", "echo hunter22"))
	history, err := s.History(id, "nickserv", 1<<50, 1)
	check(t, err)
	stored, err := d.History(id, "nickserv", 1<<50, 1)
	check(t, err)
	events, _ := f.take()
	if history[0].Text != "echo hunter22" || stored[0].Text != "echo ********" || !strings.Contains(events[0], "hunter22") || strings.Contains(events[0], "RawText") {
		t.Fatal(history, stored, events)
	}
	s.ScrubDebugOverlay()
	s.ScrubDebugOverlay()
	history, err = s.History(id, "nickserv", 1<<50, 1)
	check(t, err)
	if events, _ = f.take(); len(events) != 1 || !strings.HasPrefix(events[0], "messages_masked [") || strings.Contains(events[0], "hunter22") || history[0].Text != "echo ********" {
		t.Fatal(events, history)
	}
}

func TestForgetAndReset(t *testing.T) {
	s, d, _, id := setup(t, true)
	check(t, s.Log(id, "#a", "privmsg", "bob", "x"))
	check(t, s.Disconnect(id))
	check(t, d.DeleteNetwork(id))
	s.Forget(id)
	if _, err := s.State(id); err == nil {
		t.Fatal("deleted network still has state")
	}
	n, err := d.SaveNetwork("", patch(t, `{"host":"other"}`))
	check(t, err)
	check(t, s.MarkRead(n.ID, "#kept"))
	check(t, s.Reset())
	if state, _ := s.State(n.ID); len(state.Buffers) != 1 {
		t.Fatal(state)
	}
}

func TestConcurrentUse(t *testing.T) {
	s, _, _, id := setup(t, true)
	var wg sync.WaitGroup
	for w := range 4 {
		wg.Go(func() {
			for i := range 60 {
				target := fmt.Sprintf("#%d", w%2)
				if err := s.Log(id, target, "privmsg", "Bot", fmt.Sprintf("#%d 1x [1M] file%d.zip", i+1, i)); err != nil {
					t.Error(err)
				}
				switch i % 20 {
				case 0:
					if err := s.Send(id, target, "own"); err != nil {
						t.Error(err)
					}
				case 5:
					s.MarkRead(id, target)
				case 10:
					s.State(id)
					s.ScrubDebugOverlay()
				case 15:
					s.SetUsers(id, target, []models.User{{Nick: "Bot"}})
					s.BotPresent(id, "Bot", target)
				}
			}
		})
	}
	wg.Wait()
	total := 0
	for _, target := range []string{"#0", "#1"} {
		history, err := s.History(id, target, 1<<50, 500)
		check(t, err)
		total += len(history)
	}
	if total != 4*63 {
		t.Fatal(total)
	}
}

func TestChannelUpdateUsers(t *testing.T) {
	s, _, f, id := setup(t, true)
	check(t, s.SetJoined(id, "#chat", true))
	check(t, s.SetUsers(id, "#chat", []models.User{{Nick: "alice"}}))
	f.take()
	check(t, s.Log(id, "#chat", "privmsg", "alice", "hello"))
	check(t, s.batch.Flush())
	check(t, s.MarkRead(id, "#chat"))
	check(t, s.SetJoined(id, "#chat", false))
	events, _ := f.take()
	var updates []map[string]json.RawMessage
	for _, event := range events {
		if data, ok := strings.CutPrefix(event, "channel_update "); ok {
			var update map[string]json.RawMessage
			check(t, json.Unmarshal([]byte(data), &update))
			updates = append(updates, update)
		}
	}
	if len(updates) != 3 || updates[0]["users"] != nil || updates[1]["users"] != nil ||
		string(updates[0]["unread"]) != "1" || string(updates[1]["unread"]) != "0" ||
		string(updates[2]["joined"]) != "false" || string(updates[2]["users"]) != "[]" {
		t.Fatal(events)
	}
}

func TestCoalesceUsers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, _, f, id := setup(t, true)
		s.usersFlushDelay = 10 * time.Millisecond
		c := &connection{
			engine: &engine{Store: s}, Network: models.Network{PublicNetwork: models.PublicNetwork{ID: id}}, nick: "me",
			names: map[string][]models.User{}, prune: map[departure]time.Time{},
			prefixModes: "ov", symbols: "@+",
		}
		assertUpdates := func(want ...string) {
			t.Helper()
			events, _ := f.take()
			var got []string
			for _, event := range events {
				if data, ok := strings.CutPrefix(event, "users_update "); ok {
					var update struct{ Users []models.User }
					check(t, json.Unmarshal([]byte(data), &update))
					var names []string
					for _, u := range update.Users {
						names = append(names, u.Prefix+u.Nick)
					}
					got = append(got, strings.Join(names, " "))
				}
			}
			if !slices.Equal(got, want) {
				t.Fatalf("users_update got %q, want %q", got, want)
			}
		}
		flush := func() {
			time.Sleep(s.usersFlushDelay)
			synctest.Wait()
		}
		c.membership("JOIN", "me", []string{"#chat"})
		c.addNames("#chat", "me @alice")
		c.endNames("#chat")
		assertUpdates("me @alice")
		flush()
		assertUpdates()

		for i := range 20 {
			nick := fmt.Sprintf("guest%d", i)
			c.membership("JOIN", nick, []string{"#CHAT"})
			c.rename("QUIT", nick, "")
		}
		c.membership("JOIN", "bob", []string{"#chat"})
		c.rename("NICK", "bob", "carol")
		c.mode([]string{"#chat", "+v", "carol"})
		assertUpdates()
		flush()
		assertUpdates("me @alice +carol")

		c.membership("PART", "alice", []string{"#chat"})
		c.membership("PART", "me", []string{"#chat"})
		assertUpdates("")
		flush()
		assertUpdates()

		c.membership("JOIN", "me", []string{"#chat"})
		check(t, s.Disconnect(id))
		flush()
		assertUpdates()
	})
}
