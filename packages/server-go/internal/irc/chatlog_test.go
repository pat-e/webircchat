package irc

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"webircchat/internal/db"
	"webircchat/internal/models"
	"webircchat/internal/parser"
)

const day = 24 * time.Hour

func save(t *testing.T, d *db.DB, id, target, kind, from, text string, at time.Time) {
	t.Helper()
	m := models.Message{NetworkID: id, Target: target, Type: kind, FromNick: from, Text: text, Timestamp: at.UnixMilli()}
	if isChannel(target) {
		m.DetectedPacks = parser.ParsePackAnnouncements(text, from)
	}
	_, err := d.Message(m)
	check(t, err)
}

func read(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	check(t, err)
	if !utf8.Valid(data) {
		t.Fatalf("%q", data)
	}
	return string(data)
}

func files(t *testing.T, s *Store) []string {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(s.ChatlogDir, "*"))
	check(t, err)
	hidden, err := filepath.Glob(filepath.Join(s.ChatlogDir, ".*"))
	check(t, err)
	return append(paths, hidden...)
}

func texts(t *testing.T, d *db.DB, id, target string) string {
	t.Helper()
	messages, err := d.History(id, target, 1<<50, 1000)
	check(t, err)
	var list []string
	for _, m := range messages {
		list = append(list, m.Text)
	}
	return strings.Join(list, "|")
}

func TestExportFormat(t *testing.T) {
	s, d, _, id := setup(t, false)
	_, err := d.SaveNetwork(id, patch(t, `{"name":"My / \"Net\""}`))
	check(t, err)
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.Local)
	for _, m := range [][3]string{
		{"privmsg", "bob", "\x02hi\x02 \x0304,01red\x03 \x04ff0000hex\x04 caf\u00e9 \x1fend\x0f\u0085"},
		{"action", "bob", "waves"},
		{"notice", "bob", "note"},
		{"notice", "", "from server"},
		{"join", "bob", "join"},
		{"part", "bob", "part"},
		{"quit", "bob", "Ping timeout"},
		{"nick", "bob", "rob"},
		{"topic", "bob", "News"},
		{"system", "", "Note"},
		{"error", "", "[404] No"},
		{"ctcp", "bob", "VERSION"},
		{"privmsg", "bob", "bad \xff byte"},
	} {
		save(t, d, id, "#a", m[0], m[1], m[2], at)
	}
	// An export also includes messages that are still waiting for a batch.
	check(t, s.Log(id, "#a", "privmsg", "bob", "pending"))
	got, err := s.Export(id, "#a")
	check(t, err)
	if !got.OK || got.MessageCount != 14 || got.Path != filepath.Join(s.ChatlogDir, got.Filename) ||
		!regexp.MustCompile(`^\d{4}-\d\d-\d\d_\d\d-\d\d-\d\d_My_Net_#a\.txt$`).MatchString(got.Filename) {
		t.Fatal(got)
	}
	header, body, _ := strings.Cut(read(t, got.Path), "\n")
	if !regexp.MustCompile(`^# WebIRCChat chatlog — My / "Net" / #a \(exported \d{4}-\d\d-\d\d \d\d:\d\d:\d\d\)$`).MatchString(header) {
		t.Fatal(header)
	}
	const stamp = "[2026-01-02 03:04:05] "
	want := ""
	for _, line := range []string{
		"<bob> hi red hex café end", "* bob waves", "-bob- note", "-server- from server", "--- bob: join", "--- bob: part",
		"--- bob: quit (Ping timeout)", "--- bob: now known as rob", "--- bob: topic: News", "--- Note", "--- [404] No", "--- bob: VERSION",
		"<bob> bad \uFFFD byte",
	} {
		want += stamp + line + "\n"
	}
	if !strings.HasPrefix(body, want) || !strings.HasSuffix(body, "] <bob> pending\n") || strings.Count(body, "\n") != 14 {
		t.Fatalf("got\n%s\nwant\n%s", body, want)
	}
	if n := len(files(t, s)); n != 1 {
		t.Fatal(files(t, s))
	}
	if _, err := s.Export("unknown", "#a"); err == nil {
		t.Fatal("unknown network")
	}
}

func TestExportNames(t *testing.T) {
	for in, want := range map[string]string{
		"*status": "status", "#chan": "#chan", "../../etc/passwd": "etc_passwd", "..": "x", "": "x", "a<b>:c": "a_b_c",
		"日本": "日本", "nick[away]": "nick_away", strings.Repeat("é", 100): strings.Repeat("é", 40),
	} {
		if got := safeName(in, "x"); got != want {
			t.Errorf("%q: %q", in, got)
		}
	}
	dir := filepath.Join(t.TempDir(), "new")
	for i, want := range []string{"a.txt", "a (1).txt", "a (2).txt"} {
		path, err := writeChatlog(dir, "a.txt", fmt.Sprint(i))
		check(t, err)
		if filepath.Base(path) != want || read(t, path) != fmt.Sprint(i) {
			t.Fatal(path)
		}
	}
}

func TestExportMasksNickServ(t *testing.T) {
	s, d, _, id := setup(t, false)
	now := time.Now()
	// Raw rows can remain from an old database.
	save(t, d, id, "NickServ", "privmsg", "me", "IDENTIFY rawsecret", now)
	save(t, d, id, "NickServ", "privmsg", "me", "\x02IDENTIFY\x02 rawsecret", now)
	save(t, d, id, "NickServ", "privmsg", "me", "GHOST me hunter22", now)
	save(t, d, id, "NickServ", "notice", "NickServ", "Your password is rawsecret.", now)
	save(t, d, id, "NickServ", "notice", "NickServ", "echo hun\x02ter22", now)
	save(t, d, id, "NickServ", "notice", "NickServ", "Register a nick first", now)
	save(t, d, id, "#a", "notice", "NickServ", "password: rawsecret", now)
	_, err := d.UpdateSettings(patch(t, `{"debugShowPasswords":true}`))
	check(t, err)
	check(t, s.Log(id, "NickServ", "privmsg", "me", "IDENTIFY rawsecret"))
	for target, masks := range map[string]int{"nickserv": 6, "#a": 1} {
		got, err := s.Export(id, target)
		check(t, err)
		text := read(t, got.Path)
		if strings.Contains(text, "rawsecret") || strings.Contains(text, "hunter22") || strings.Count(text, "********") != masks {
			t.Fatal(text)
		}
		if target == "nickserv" && !strings.Contains(text, "Register a nick first") {
			t.Fatal(text)
		}
	}
}

func TestExportAnnounces(t *testing.T) {
	s, d, _, id := setup(t, false)
	now := time.Now()
	for _, target := range []string{"#a", "Bot", "#spam"} {
		save(t, d, id, target, "privmsg", "Bot", "#5 10x [1.5G] file.zip", now)
		save(t, d, id, target, "notice", "Bot", "** To request a file, type /msg Bot xdcc send **", now)
	}
	save(t, d, id, "#a", "privmsg", "bob", "hello", now)
	export := func(target string, want int) {
		t.Helper()
		got, err := s.Export(id, target)
		check(t, err)
		if !got.OK || got.MessageCount != want || (got.Filename == "") != (want == 0) || (got.Path == "") != (want == 0) {
			t.Fatal(target, got)
		}
		if want > 0 && strings.Count(read(t, got.Path), "\n") != want+1 {
			t.Fatal(read(t, got.Path))
		}
	}
	export("#spam", 0)
	export("#empty", 0)
	if len(files(t, s)) != 0 {
		t.Fatal(files(t, s))
	}
	export("#a", 1)
	export("Bot", 2)
	_, err := d.UpdateSettings(patch(t, `{"chatlogExcludeAnnounces":false}`))
	check(t, err)
	export("#a", 3)
	export("#spam", 2)
}

func TestClear(t *testing.T) {
	yes, no := true, false
	for _, c := range []struct {
		name     string
		setting  bool
		export   *bool
		text     string
		exported bool
	}{
		{"setting on", true, nil, "hi", true},
		{"setting off", false, nil, "hi", false},
		{"forced", false, &yes, "hi", true},
		{"refused", true, &no, "hi", false},
		{"only announces", true, nil, "#5 1x [1M] a.zip", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, d, f, id := setup(t, true)
			_, err := d.UpdateSettings(patch(t, fmt.Sprintf(`{"chatlogAutoExportOnClear":%t}`, c.setting)))
			check(t, err)
			check(t, s.SetJoined(id, "#a", true))
			check(t, s.Log(id, "#a", "privmsg", "bob", c.text))
			check(t, s.Log(id, "#b", "privmsg", "bob", "other"))
			check(t, s.batch.Flush())
			f.take()
			got, err := s.Clear(id, "#a", c.export)
			check(t, err)
			want := "Chat cleared"
			if c.exported {
				want += " (exported 1 message to " + got.Filename + ")"
			}
			if !got.OK || got.Exported != c.exported || (got.Filename != "") != c.exported || (got.MessageCount == 1) != c.exported || len(files(t, s)) != map[bool]int{true: 1}[c.exported] {
				t.Fatal(got, files(t, s))
			}
			if texts(t, d, id, "#a") != want || texts(t, d, id, "#b") != "other" {
				t.Fatal(texts(t, d, id, "#a"))
			}
			if b := buffer(t, s, id, "#a"); !b.Joined || b.Unread+b.AnnounceUnread+b.Mentions != 0 {
				t.Fatal(b)
			}
			events, lines := f.take()
			if len(lines) != 0 || len(events) != 3 || !strings.HasPrefix(events[0], "channel_update ") || !strings.HasPrefix(events[1], "cleared ") ||
				!strings.HasPrefix(events[2], "message ") || !strings.Contains(events[2], `"type":"system","fromNick":"","text":"`+want+`"`) {
				t.Fatal(events, lines)
			}
			// Clearing again replaces the notice without exporting it.
			if got, err = s.Clear(id, "#a", &yes); err != nil || got.Exported || texts(t, d, id, "#a") != "Chat cleared" {
				t.Fatal(got, err)
			}
		})
	}
}

func TestClearKeepsMessagesWithoutExport(t *testing.T) {
	s, d, f, id := setup(t, true)
	s.ChatlogDir = filepath.Join(t.TempDir(), "file")
	check(t, os.WriteFile(s.ChatlogDir, nil, 0600))
	check(t, s.Log(id, "#a", "privmsg", "bob", "hi"))
	check(t, s.batch.Flush())
	f.take()
	if _, err := s.Clear(id, "#a", nil); err == nil {
		t.Fatal("exported into a file")
	}
	if events, _ := f.take(); len(events) != 0 || texts(t, d, id, "#a") != "hi" || buffer(t, s, id, "#a").Unread != 1 {
		t.Fatal(events)
	}
	if _, err := s.Clear("unknown", "#a", new(bool)); err == nil {
		t.Fatal("unknown network")
	}
}

// Every message must be in an export or still in the history.
func TestClearLosesNothing(t *testing.T) {
	s, d, _, id := setup(t, true)
	const total = 600
	var wg sync.WaitGroup
	wg.Go(func() {
		for i := range total {
			if err := s.Log(id, "#a", "privmsg", "bob", fmt.Sprintf("line-%d.", i)); err != nil {
				t.Error(err)
			}
		}
	})
	for range 10 {
		_, err := s.Clear(id, "#a", nil)
		check(t, err)
	}
	wg.Wait()
	_, err := s.Clear(id, "#a", nil)
	check(t, err)
	all := texts(t, d, id, "#a")
	for _, path := range files(t, s) {
		all += read(t, path)
	}
	for i := range total {
		if n := strings.Count(all, fmt.Sprintf("line-%d.", i)); n != 1 {
			t.Fatalf("line %d: %d times", i, n)
		}
	}
}

func TestSweep(t *testing.T) {
	s, d, f, id := setup(t, true)
	check(t, s.SetJoined(id, "#a", true))
	now := time.Now()
	fill := func() {
		save(t, d, id, "#a", "privmsg", "bob", "old", now.Add(-8*day))
		save(t, d, id, "#a", "privmsg", "Bot", "#5 1x [1M] a.zip", now.Add(-8*day))
		save(t, d, id, "#a", "privmsg", "bob", "recent", now.Add(-6*day))
		save(t, d, id, "NickServ", "privmsg", "me", "IDENTIFY rawsecret", now.Add(-8*day))
		save(t, d, id, "#new", "privmsg", "bob", "recent", now)
		save(t, d, id, "#spam", "privmsg", "Bot", "#5 1x [1M] a.zip", now.Add(-8*day))
	}
	fill()
	f.take()
	check(t, s.Sweep(t.Context(), now))
	if texts(t, d, id, "#a") != "old|#5 1x [1M] a.zip|recent" || len(files(t, s)) != 0 {
		t.Fatal("swept while off")
	}
	_, err := d.UpdateSettings(patch(t, `{"chatRetentionDays":7}`))
	check(t, err)
	stopped, cancel := context.WithCancel(t.Context())
	cancel()
	check(t, s.Sweep(stopped, now))
	if len(files(t, s)) != 0 {
		t.Fatal("swept after shutdown")
	}
	check(t, s.Sweep(t.Context(), now))
	kept := func() {
		t.Helper()
		if texts(t, d, id, "#a") != "recent" || texts(t, d, id, "#new") != "recent" || texts(t, d, id, "NickServ") != "" || texts(t, d, id, "#spam") != "" {
			t.Fatal(texts(t, d, id, "#a"))
		}
	}
	kept()
	paths := files(t, s)
	if len(paths) != 2 {
		t.Fatal(paths)
	}
	for _, path := range paths {
		text := read(t, path)
		want := "<bob> old\n"
		if strings.Contains(path, "NickServ") {
			want = "<me> IDENTIFY ********\n"
		}
		if !strings.HasSuffix(path, "_archive.txt") || strings.Count(text, "\n") != 2 || !strings.HasSuffix(text, want) {
			t.Fatal(path, text)
		}
	}
	events, lines := f.take()
	if len(events) != 0 || len(lines) != 0 || !buffer(t, s, id, "#a").Joined {
		t.Fatal(events, lines)
	}
	check(t, s.Sweep(t.Context(), now))
	if len(files(t, s)) != 2 {
		t.Fatal("archived twice")
	}

	_, err = d.UpdateSettings(patch(t, `{"chatlogAutoExportOnClear":false}`))
	check(t, err)
	check(t, d.ClearMessages(id, "#a"))
	check(t, d.ClearMessages(id, "#new"))
	fill()
	check(t, s.Sweep(t.Context(), now))
	kept()
	if len(files(t, s)) != 2 {
		t.Fatal("archived while off")
	}

	// Nothing is deleted when the archive cannot be written.
	_, err = d.UpdateSettings(patch(t, `{"chatlogAutoExportOnClear":true}`))
	check(t, err)
	save(t, d, id, "#b", "privmsg", "bob", "old", now.Add(-8*day))
	s.ChatlogDir = filepath.Join(t.TempDir(), "file")
	check(t, os.WriteFile(s.ChatlogDir, nil, 0600))
	if err = s.Sweep(t.Context(), now); err == nil || texts(t, d, id, "#b") != "old" {
		t.Fatal(err)
	}
}
