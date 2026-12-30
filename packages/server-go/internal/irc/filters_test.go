package irc

import (
	"fmt"
	"os"
	"strings"
	"testing"

	"webircchat/internal/models"
	"webircchat/internal/parser"
	"webircchat/internal/yamlstore"
)

func setFilters(s *Store, content string) {
	rules := parser.ParseCustomFilters(content)
	s.CustomFilters = func() *parser.CustomFilters { return rules }
}

func history(t *testing.T, s *Store, id, target string, limit int, filter models.HistoryFilter) string {
	t.Helper()
	rows, err := s.FilteredHistory(id, target, 1<<50, limit, filter)
	check(t, err)
	got := make([]string, len(rows))
	for i, m := range rows {
		got[i] = m.Text
	}
	return strings.Join(got, "|")
}

func TestCustomFilterScope(t *testing.T) {
	s, _, _, id := setup(t, true)
	setFilters(s, "spam\nnick:me\nnick:NickServ\nnick:Searcher\nnick:renamed")
	hide := models.HistoryFilter{HideFiltered: true}
	for _, target := range []string{models.Status, "NickServ", "bob"} {
		for _, kind := range []string{"privmsg", "notice", "action"} {
			check(t, s.Log(id, target, kind, "NickServ", "spam"))
		}
		if b := buffer(t, s, id, target); b.FilteredUnread != 0 {
			t.Error(target, b)
		}
		if got := history(t, s, id, target, 10, hide); got != "spam|spam|spam" {
			t.Error(target, got)
		}
	}
	// The user's own messages, also under an earlier name of this connection.
	check(t, s.Log(id, "#own", "privmsg", "ME", "spam 1"))
	check(t, s.Send(id, "#own", "/me spam 2"))
	s.mu.Lock()
	s.networks[id].Nick = "renamed"
	s.mu.Unlock()
	check(t, s.Log(id, "#own", "privmsg", "renamed", "spam 3"))
	for _, kind := range []string{"join", "part", "quit", "nick", "topic", "system"} {
		check(t, s.Log(id, "#own", kind, "spam", "spam"))
	}
	if got := history(t, s, id, "#own", 20, hide); got != "spam 1|spam 2|spam 3"+strings.Repeat("|spam", 6) {
		t.Error(got)
	}
	if b := buffer(t, s, id, "#own"); b.Unread != 0 {
		t.Error(b)
	}
	// A reply to the user's search stays, but the bot's other messages do not.
	check(t, s.Log(id, "#s", "privmsg", "renamed", "!s movie"))
	check(t, s.Log(id, "#s", "privmsg", "Searcher", "1) Movie spam - /msg Bot xdcc send #42"))
	check(t, s.Log(id, "#s", "privmsg", "Searcher", "hello"))
	hide.HideAnnounces = true
	if got := history(t, s, id, "#s", 20, hide); got != "!s movie|1) Movie spam - /msg Bot xdcc send #42" {
		t.Error(got)
	}
	if b := buffer(t, s, id, "#s"); b.Unread != 2 || b.FilteredUnread != 1 || b.AnnounceUnread+b.FilteredAnnounceUnread != 0 {
		t.Error(b)
	}
}

func TestCustomFiltersDoNotWriteToDisk(t *testing.T) {
	dir := t.TempDir()
	s, d, f, id := setupIn(t, dir, true)
	setFilters(s, ".:: #MOVIEGODS ::.\nnick:!s")
	check(t, s.Log(id, "#a", "privmsg", "bob", "human"))
	check(t, s.batch.Flush())
	check(t, d.SavePacks())
	f.take()
	before := configFiles(t, dir)
	const spam = 3000
	for i := range spam {
		check(t, s.Log(id, "#a", "privmsg", "Bot", fmt.Sprintf("\x02.:: \x0304#MovieGods\x0f ::. hey me %d", i)))
		check(t, s.Log(id, "#a", "notice", "!S", "hello"))
	}
	// A pack line of a filtered sender is still indexed.
	check(t, s.Log(id, "#a", "privmsg", "!s", "#7  5x [1.5G] Some.Movie.mkv"))
	check(t, s.batch.Flush())
	if got := history(t, s, id, "#a", 500, models.HistoryFilter{HideFiltered: true}); got != "human" {
		t.Fatal(got)
	}
	if rows, err := s.History(id, "#a", 1<<50, 500); err != nil || len(rows) != 201 {
		t.Fatal(len(rows), err)
	}
	if after := configFiles(t, dir); after != before {
		t.Fatalf("wrote to disk\n%s\n%s", before, after)
	}
	if _, _, err := d.PackInfo(id, "!s", 7); err != nil {
		t.Fatal(err)
	}
	// Every message was delivered, none as a mention.
	events, _ := f.take()
	text := strings.Join(events, "\n")
	if strings.Count(text, "message {") != 2*spam+1 || strings.Contains(text, `"isMention":true`) {
		t.Fatal(strings.Count(text, "message {"))
	}
	// Only the 200 filtered messages that are still in memory count.
	if b := buffer(t, s, id, "#a"); b.Unread != 201 || b.FilteredUnread != 199 || b.AnnounceUnread != 1 || b.FilteredAnnounceUnread != 1 || b.Mentions != 0 {
		t.Fatal(b)
	}
	// Clearing exports only the conversation, even when announces are included.
	_, err := d.UpdateSettings(patch(t, `{"chatlogExcludeAnnounces":false}`))
	check(t, err)
	export := true
	result, err := s.Clear(id, "#a", &export)
	check(t, err)
	if data, _ := os.ReadFile(result.Path); result.MessageCount != 1 || strings.Contains(strings.ToLower(string(data)), "moviegods") {
		t.Fatal(result, string(data))
	}
	if b := buffer(t, s, id, "#a"); b.FilteredUnread+b.FilteredAnnounceUnread != 0 {
		t.Fatal(b)
	}
}

func TestCustomFilteredCounters(t *testing.T) {
	s, _, _, id := setup(t, true)
	files, err := yamlstore.Open(t.TempDir(), t.TempDir())
	check(t, err)
	s.ui = files.UI
	setFilters(s, "nick:Bot")
	check(t, s.Log(id, "#a", "privmsg", "bob", "human"))
	check(t, s.Log(id, "#a", "privmsg", "Other", announcement))
	check(t, s.Log(id, "#a", "privmsg", "Bot", announcement))
	check(t, s.Log(id, "#a", "privmsg", "Bot", "hey me"))
	expect := func(want [5]int) {
		t.Helper()
		check(t, s.batch.Flush())
		b := buffer(t, s, id, "#a")
		if got := [5]int{b.Unread, b.AnnounceUnread, b.FilteredUnread, b.FilteredAnnounceUnread, b.Mentions}; got != want {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
	expect([5]int{4, 2, 1, 1, 0})
	for want, filter := range map[string]models.HistoryFilter{
		"human|" + announcement + "|" + announcement + "|hey me": {},
		"human|hey me":          {HideAnnounces: true},
		"human|" + announcement: {HideFiltered: true},
		"human":                 {HideAnnounces: true, HideFiltered: true},
	} {
		if got := history(t, s, id, "#a", 10, filter); got != want {
			t.Errorf("%+v: %s", filter, got)
		}
	}
	// While the filter is off, a matching message can still be a mention.
	_, err = files.UI.Update(patch(t, `{"hideCustomFilters":false}`))
	check(t, err)
	check(t, s.Log(id, "#a", "privmsg", "Bot", "hey me"))
	expect([5]int{5, 2, 2, 1, 1})
	check(t, s.MarkRead(id, "#a"))
	expect([5]int{})
}

func TestCustomFilterHistoryPagination(t *testing.T) {
	s, d, _, id := setup(t, true)
	for _, text := range []string{"a", "b", "c", "d"} {
		// Saved before the rule existed.
		for range 305 {
			check(t, s.Log(id, "#a", "privmsg", "Bot", "Visit #MOVIEGODS now"))
		}
		check(t, s.Log(id, "#a", "privmsg", "alice", text))
	}
	check(t, s.batch.Flush())
	if rows, err := d.History(id, "#a", 1<<50, 500); err != nil || len(rows) != 500 {
		t.Fatal(len(rows), err)
	}
	setFilters(s, "#moviegods")
	for range 250 {
		check(t, s.Log(id, "#a", "privmsg", "Bot", "Visit #MOVIEGODS now"))
	}
	check(t, s.Log(id, "#a", "privmsg", "alice", "e"))
	filter := models.HistoryFilter{HideFiltered: true}
	before := int64(1 << 50)
	for _, want := range []string{"de", "bc", "a", ""} {
		page, err := s.FilteredHistory(id, "#a", before, 2, filter)
		check(t, err)
		got := ""
		for _, m := range page {
			got += m.Text
		}
		if got != want {
			t.Fatalf("got %q, want %q", got, want)
		}
		if len(page) > 0 {
			before = page[0].ID
		}
	}
	// Without rules, nothing is hidden.
	setFilters(s, "")
	if got := history(t, s, id, "#a", 2, filter); got != "Visit #MOVIEGODS now|e" {
		t.Fatal(got)
	}
}
