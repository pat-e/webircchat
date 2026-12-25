package irc

import (
	"compress/gzip"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"webircchat/internal/models"
)

const announcement = "250 packs offered"

func counters(t *testing.T, s *Store, id, target string) [3]int {
	t.Helper()
	check(t, s.batch.Flush())
	b := buffer(t, s, id, target)
	return [3]int{b.Unread, b.AnnounceUnread, b.Mentions}
}

func gunzip(t *testing.T, path string) string {
	t.Helper()
	f, err := os.Open(path)
	check(t, err)
	defer f.Close()
	z, err := gzip.NewReader(f)
	check(t, err)
	data, err := io.ReadAll(z)
	check(t, err)
	return string(data)
}

func TestPrunedMessagesAreNotUnread(t *testing.T) {
	t.Setenv("HISTORY_LIMIT", "5")
	s, _, f, id := setup(t, true)
	expect := func(want [3]int) {
		t.Helper()
		if got := counters(t, s, id, "#a"); got != want {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
	log := func(count int, kind, from, text string) {
		t.Helper()
		for range count {
			check(t, s.Log(id, "#a", kind, from, text))
		}
	}
	log(1, "privmsg", "bob", "hey me")
	log(1, "privmsg", "bob", "hello")
	expect([3]int{2, 0, 1})
	// Events leave conversation unread until newer chat displaces it.
	log(6, "join", "carol", "join")
	expect([3]int{2, 0, 1})
	log(4, "privmsg", "me", "own")
	expect([3]int{1, 0, 0})
	f.take()
	log(1, "privmsg", "me", "own")
	expect([3]int{})
	if events, _ := f.take(); !strings.Contains(strings.Join(events, "\n"), `"target":"#a","topic":"","unread":0`) {
		t.Fatal(events)
	}

	// Each kind is limited separately, also when a batch exceeds the limit itself.
	log(8, "privmsg", "Bot", announcement)
	expect([3]int{5, 5, 0})
	log(2, "part", "carol", "left")
	expect([3]int{3, 3, 0})
	log(2, "privmsg", "Bot", announcement)
	log(3, "privmsg", "bob", "hey me")
	expect([3]int{6, 3, 3})
	log(20, "privmsg", "Bot", announcement)
	expect([3]int{8, 5, 3})
	log(9, "privmsg", "bob", "hello")
	expect([3]int{10, 5, 0})

	// Reading resets the count, also for messages without an ID.
	log(2, "privmsg", "bob", "hello")
	check(t, s.MarkRead(id, "#a"))
	expect([3]int{})
	log(1, "privmsg", "bob", "hey me")
	expect([3]int{1, 0, 1})
	log(5, "privmsg", "me", "own")
	expect([3]int{})
}

func TestSweptMessagesAreNotUnread(t *testing.T) {
	s, d, f, id := setup(t, true)
	_, err := d.UpdateSettings(patch(t, `{"chatRetentionDays":1}`))
	check(t, err)
	check(t, s.Log(id, "#a", "privmsg", "bob", "hey me"))
	if got := counters(t, s, id, "#a"); got != [3]int{1, 0, 1} {
		t.Fatal(got)
	}
	f.take()
	check(t, s.Sweep(t.Context(), time.Now().Add(2*day)))
	if got := counters(t, s, id, "#a"); got != [3]int{} {
		t.Fatal(got)
	}
	if events, _ := f.take(); len(events) != 1 || !strings.HasPrefix(events[0], "channel_update ") {
		t.Fatal(events)
	}
}

func TestChannelEventsShareAnnounceLimit(t *testing.T) {
	t.Setenv("HISTORY_LIMIT", "80") // below 100, pruning is exact
	s, d, _, id := setup(t, true)
	const target = "#busy"
	log := func(kind, text string) {
		t.Helper()
		check(t, s.Log(id, target, kind, "bob", text))
	}
	for i := range 80 {
		log("privmsg", fmt.Sprintf("chat %d", i))
	}
	kinds := []string{"join", "part", "quit", "nick"}
	for i := range 300 {
		log(kinds[i%4], "event")
	}
	check(t, s.batch.Flush())
	rows, err := d.History(id, target, 1<<50, 1000)
	check(t, err)
	if len(rows) != 160 {
		t.Fatalf("got %d rows, want 80 chat and 80 events", len(rows))
	}
	for i, m := range rows {
		if m.IsAnnounce || (i < 80 && m.Text != fmt.Sprintf("chat %d", i)) || (i >= 80 && m.Type != kinds[i%4]) {
			t.Fatalf("unexpected row %d: %+v", i, m)
		}
	}
	info, err := s.ArchiveInfo(id, target)
	check(t, err)
	if info.HasTxt || len(info.DeepArchives) != 0 {
		t.Fatal(info)
	}
	for range 39 {
		log("privmsg", announcement)
	}
	check(t, s.batch.Flush())
	rows, err = d.History(id, target, 1<<50, 1000)
	check(t, err)
	if len(rows) != 160 || rows[120].IsAnnounce || !rows[121].IsAnnounce {
		t.Fatal("expected 80 chat messages, 41 events and 39 announces")
	}
	log("privmsg", "new chat")
	check(t, s.batch.Flush())
	rows, err = d.History(id, target, 1<<50, 1000)
	check(t, err)
	if len(rows) != 160 || rows[0].Text != "chat 1" {
		t.Fatal("expected only the oldest chat message to spill")
	}
	stem, err := s.archiveStem(id, target)
	check(t, err)
	if text := read(t, stem+".txt"); strings.Count(text, "\n") != 1 || !strings.HasSuffix(text, "] <bob> chat 0\n") {
		t.Fatal(text)
	}
}

func TestArchiveSpillover(t *testing.T) {
	t.Setenv("HISTORY_LIMIT", "2")
	s, d, _, id := setup(t, true)
	_, err := d.SaveNetwork(id, patch(t, `{"name":"My / Net"}`))
	check(t, err)
	dir := filepath.Join(s.ChatlogDir, "archive", "My_Net")
	for _, text := range []string{"one", "\x02two\x02", "three"} {
		check(t, s.Log(id, "#Chat", "privmsg", "bob", text))
		check(t, s.Log(id, "#Chat", "privmsg", "Bot", announcement))
	}
	check(t, s.Log(id, "#Chat", "join", "carol", "join"))
	check(t, s.batch.Flush())
	text := read(t, filepath.Join(dir, "#chat.txt"))
	if strings.Count(text, "\n") != 1 || !strings.HasSuffix(text, "] <bob> one\n") {
		t.Fatal(text)
	}

	// The notice of a cleared chat is not worth archiving.
	_, err = s.Clear(id, "#Chat", new(bool))
	check(t, err)
	for range 3 {
		check(t, s.Log(id, "#Chat", "action", "bob", "waves"))
	}
	check(t, s.batch.Flush())
	if text = read(t, filepath.Join(dir, "#chat.txt")); strings.Count(text, "\n") != 2 || !strings.HasSuffix(text, "] * bob waves\n") {
		t.Fatal(text)
	}

	// Raw rows can remain from an old database.
	now := time.Now()
	save(t, d, id, "NickServ", "privmsg", "me", "IDENTIFY rawsecret", now)
	save(t, d, id, "NickServ", "privmsg", "me", "\x02IDENTIFY\x02 rawsecret", now)
	save(t, d, id, "NickServ", "notice", "NickServ", "echo hun\x02ter22", now)
	save(t, d, id, "#Chat", "notice", "NickServ", "password: rawsecret", now)
	check(t, s.Log(id, "NickServ", "privmsg", "me", "IDENTIFY rawsecret"))
	for range 2 {
		check(t, s.Log(id, "NickServ", "notice", "NickServ", "ok"))
		check(t, s.Log(id, "#Chat", "privmsg", "bob", "ok"))
	}
	check(t, s.batch.Flush())
	matches, err := filepath.Glob(filepath.Join(dir, "*.txt"))
	check(t, err)
	masked := ""
	for _, path := range matches {
		masked += read(t, path)
	}
	if len(matches) != 2 || strings.Contains(masked, "rawsecret") || strings.Contains(masked, "hunter22") || strings.Count(masked, "********") != 5 {
		t.Fatal(matches, masked)
	}

	// Without the setting, pruned messages are dropped.
	_, err = d.UpdateSettings(patch(t, `{"chatlogArchivePruned":false}`))
	check(t, err)
	for range 5 {
		check(t, s.Log(id, "#off", "privmsg", "bob", "gone"))
	}
	check(t, s.batch.Flush())
	if info, err := s.ArchiveInfo(id, "#off"); err != nil || info.HasTxt || texts(t, d, id, "#off") != "gone|gone" {
		t.Fatal(info, err)
	}

	// A failed archive keeps the messages and their unread count.
	_, err = d.UpdateSettings(patch(t, `{"chatlogArchivePruned":true}`))
	check(t, err)
	good := s.ChatlogDir
	s.ChatlogDir = filepath.Join(t.TempDir(), "file")
	check(t, os.WriteFile(s.ChatlogDir, nil, 0600))
	for i := range 4 {
		check(t, s.Log(id, "#keep", "privmsg", "bob", fmt.Sprint(i)))
	}
	if got := counters(t, s, id, "#keep"); got[0] != 4 || texts(t, d, id, "#keep") != "0|1|2|3" {
		t.Fatal(got, texts(t, d, id, "#keep"))
	}
	s.ChatlogDir = good
	check(t, s.Log(id, "#keep", "privmsg", "bob", "4"))
	if got := counters(t, s, id, "#keep"); got[0] != 2 || texts(t, d, id, "#keep") != "3|4" {
		t.Fatal(got, texts(t, d, id, "#keep"))
	}
	if text = read(t, filepath.Join(dir, "#keep.txt")); strings.Count(text, "\n") != 3 {
		t.Fatal(text)
	}
}

func TestArchiveNames(t *testing.T) {
	s, d, _, id := setup(t, false)
	seen := map[string]string{}
	for _, target := range []string{"#chat", "nick[a]", "nick{a}", "nick_a", "*status", "status", "../x", "x"} {
		name := archiveName(target)
		if other, taken := seen[name]; taken || strings.ContainsAny(name, "/*") {
			t.Errorf("%s and %s share %s", target, other, name)
		}
		seen[name] = target
	}
	if archiveName("#Chat") != "#chat" {
		t.Error(archiveName("#Chat"))
	}
	// Networks are named after their host by default.
	twin, err := d.SaveNetwork("", patch(t, `{"host":"irc.test"}`))
	check(t, err)
	a, err := s.archiveStem(id, "#a")
	check(t, err)
	b, err := s.archiveStem(twin.ID, "#a")
	check(t, err)
	if a == b || !strings.HasSuffix(filepath.Dir(a), "archive/irc.test") && !strings.HasSuffix(filepath.Dir(b), "archive/irc.test") {
		t.Fatal(a, b)
	}
}

func fill(t *testing.T, s *Store, id string, from, to int) {
	t.Helper()
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.Local)
	for i := from; i < to; i++ {
		m := models.Message{Target: "#a", Type: "privmsg", FromNick: "bob", Text: fmt.Sprintf("line %03d", i), Timestamp: at.Add(time.Duration(i) * time.Second).UnixMilli()}
		check(t, s.archive(id, "#a", []models.Message{m}))
	}
}

func TestArchiveRotation(t *testing.T) {
	s, _, _, id := setup(t, false)
	s.ArchiveMaxBytes, s.ArchiveMaxRotations = 200, 3
	stem, err := s.archiveStem(id, "#a")
	check(t, err)
	const line = len("[2026-01-02 03:04:05] <bob> line 000\n")
	const lines = (200 + line - 1) / line // per file
	fill(t, s, id, 0, lines-1)
	if info, _ := s.ArchiveInfo(id, "#a"); !info.HasTxt || info.TxtBytes != int64(line*(lines-1)) || len(info.DeepArchives) != 0 {
		t.Fatal(info)
	}
	fill(t, s, id, lines-1, 2*lines+1)
	first, second := gunzip(t, stem+".2.gz"), gunzip(t, stem+".1.gz")
	if strings.Count(first, "\n") != lines || !strings.Contains(first, "line 000") || !strings.Contains(second, fmt.Sprintf("line %03d", lines)) || strings.Count(read(t, stem+".txt"), "\n") != 1 {
		t.Fatal(first, second)
	}
	fill(t, s, id, 2*lines+1, 5*lines)
	info, err := s.ArchiveInfo(id, "#a")
	check(t, err)
	if info.HasTxt || info.TxtBytes != 0 || len(info.DeepArchives) != 3 || info.DeepArchives[0].Name != "#a.1.gz" || info.DeepArchives[2].Index != 3 || info.DeepArchives[2].Bytes == 0 {
		t.Fatal(info)
	}
	if oldest := gunzip(t, stem+".3.gz"); !strings.Contains(oldest, fmt.Sprintf("line %03d", 2*lines)) {
		t.Fatal(oldest)
	}
	entries, err := os.ReadDir(filepath.Dir(stem))
	check(t, err)
	if len(entries) != 3 {
		t.Fatal(entries)
	}
	// A gap is filled before the oldest file is dropped.
	check(t, os.Remove(stem+".2.gz"))
	fill(t, s, id, 5*lines, 6*lines)
	if oldest := gunzip(t, stem+".3.gz"); !strings.Contains(oldest, fmt.Sprintf("line %03d", 2*lines)) {
		t.Fatal(oldest)
	}
}

func TestArchivePages(t *testing.T) {
	s, _, _, id := setup(t, false)
	s.ArchiveMaxBytes = 1 << 40
	empty, err := s.ArchiveMessages(id, "#a", "txt", 0, 0, 10)
	check(t, err)
	if empty.Messages == nil || len(empty.Messages) != 0 || empty.HasMore {
		t.Fatal(empty)
	}
	stem, err := s.archiveStem(id, "#a")
	check(t, err)
	fill(t, s, id, 0, 25)
	check(t, rotateArchive(stem, 10))
	fill(t, s, id, 25, 50)
	check(t, rotateArchive(stem, 10))
	fill(t, s, id, 50, 75)

	// Walk back through all files.
	next, last := 75, int64(0)
	for _, file := range []struct {
		tier, label string
		index       int
	}{{"txt", "#a.txt", 0}, {"gz", "#a.1.gz", 1}, {"gz", "#a.2.gz", 2}} {
		offset := 0
		for _, want := range []int{10, 10, 5} {
			page, err := s.ArchiveMessages(id, "#A", file.tier, file.index, offset, 10)
			check(t, err)
			offset += want
			if len(page.Messages) != want || page.HasMore != (offset < 25) || page.NextOffset != offset || page.TotalLines != 25 || page.Label != file.label || page.Generation == 0 {
				t.Fatalf("%+v", page)
			}
			for i := want - 1; i >= 0; i-- {
				next--
				m := page.Messages[i]
				if m.ID >= last || m.Text != fmt.Sprintf("line %03d", next) || m.Type != "privmsg" || m.FromNick != "bob" || m.NetworkID != id || m.DetectedPacks == nil {
					t.Fatalf("%d: %+v", next, m)
				}
				last = m.ID
			}
		}
		past, err := s.ArchiveMessages(id, "#a", file.tier, file.index, 1000, 10)
		check(t, err)
		if len(past.Messages) != 0 || past.HasMore {
			t.Fatal(past)
		}
	}
	if next != 0 || last < -(1<<53) {
		t.Fatal(next, last)
	}
	// New lines do not change the IDs of old ones, and a rotation is noticed.
	before, err := s.ArchiveMessages(id, "#a", "txt", 0, 0, 1)
	check(t, err)
	fill(t, s, id, 75, 77)
	after, err := s.ArchiveMessages(id, "#a", "txt", 0, 2, 1)
	check(t, err)
	if before.Messages[0].ID != after.Messages[0].ID || before.Generation != after.Generation {
		t.Fatal(before, after)
	}
	check(t, os.Chtimes(stem+".1.gz", time.Time{}, time.Now().Add(-time.Hour)))
	check(t, rotateArchive(stem, 10))
	if after, err = s.ArchiveMessages(id, "#a", "txt", 0, 0, 1); err != nil || after.Generation == before.Generation || len(after.Messages) != 0 {
		t.Fatal(after, err)
	}
	for _, c := range []struct {
		tier                 string
		index, offset, limit int
	}{{"zip", 1, 0, 1}, {"gz", 0, 0, 1}, {"gz", 11, 0, 1}, {"txt", 0, -1, 1}, {"txt", 0, 0, 0}} {
		if _, err := s.ArchiveMessages(id, "#a", c.tier, c.index, c.offset, c.limit); err == nil {
			t.Error(c)
		}
	}
	check(t, os.WriteFile(stem+".5.gz", []byte("broken"), 0600))
	if _, err := s.ArchiveMessages(id, "#a", "gz", 5, 0, 1); err == nil {
		t.Error("read a broken archive")
	}
}

func TestArchiveLines(t *testing.T) {
	at := time.Date(2026, 1, 2, 3, 4, 5, 0, time.Local).UnixMilli()
	for _, c := range []struct{ kind, from, text, want string }{
		{"privmsg", "bob", "a <b> c: d", ""},
		{"privmsg", "bob", "", ""},
		{"action", "bob", "waves - hi", ""},
		{"notice", "a-b-", "note - x", ""},
		{"notice", "", "from server", ""},
		{"join", "bob", "join", ""},
		{"part", "bob", "part", ""},
		{"part", "bob", "bye (now)", ""},
		{"quit", "bob", "Ping timeout", ""},
		{"nick", "bob", "rob", ""},
		{"topic", "bob", "News: today", ""},
		{"topic", "", "News", ""},
		{"system", "", "Note", ""},
		{"system", "", "Connection lost: retrying", ""},
		{"error", "", "[404] No", "system//[404] No"},
		{"ctcp", "bob", "VERSION", "system//bob: VERSION"},
	} {
		m := models.Message{Type: c.kind, FromNick: c.from, Text: c.text, Timestamp: at}
		got := parseArchiveLine(strings.TrimSuffix(chatlogLine(m, nil), "\n"))
		want := c.want
		if want == "" {
			want = c.kind + "/" + c.from + "/" + c.text
		}
		if text := got.Type + "/" + got.FromNick + "/" + got.Text; text != want || got.Timestamp != at {
			t.Errorf("got %s, want %s", text, want)
		}
	}
	for _, line := range []string{"", "edited by hand", "[] ", "[2026] <a> b"} {
		if m := parseArchiveLine(line); m.Type != "system" || m.Text != line || m.Timestamp != 0 {
			t.Errorf("%+v", m)
		}
	}
}

func TestArchiveCache(t *testing.T) {
	s, _, _, id := setup(t, false)
	stem, err := s.archiveStem(id, "#a")
	check(t, err)
	path := stem + ".txt"
	_, err = appendArchive(path, strings.Repeat("old\n", 30))
	check(t, err)
	check(t, rotateArchive(stem, 10))
	_, err = appendArchive(path, strings.Repeat("new\n", 30))
	check(t, err)

	c := &s.archiveCache
	// Keep the first buffer alive so a second ReadAll cannot reuse its address.
	buffer := func(path string) *byte {
		t.Helper()
		c.mu.Lock()
		defer c.mu.Unlock()
		for _, e := range c.entries {
			if e.path == path {
				return &e.data[0]
			}
		}
		t.Fatalf("missing cache entry for %s", path)
		return nil
	}
	for _, file := range []struct{ tier, path, text string }{
		{"txt", path, "new"}, {"gz", deepArchive(stem, 1), "old"},
	} {
		var first *byte
		for _, offset := range []int{0, 10, 20} {
			page, err := s.ArchiveMessages(id, "#a", file.tier, 1, offset, 10)
			check(t, err)
			if len(page.Messages) != 10 || page.Messages[0].Text != file.text {
				t.Fatal(page)
			}
			got := buffer(file.path)
			if first != nil && got != first {
				t.Fatalf("reloaded %s at offset %d", file.path, offset)
			}
			first = got
		}
	}
	_, err = appendArchive(path, "latest\n")
	check(t, err)
	page, err := s.ArchiveMessages(id, "#a", "txt", 0, 0, 1)
	check(t, err)
	if page.TotalLines != 31 || page.Messages[0].Text != "latest" {
		t.Fatal(page)
	}
}

func TestArchiveCacheIdleExpiry(t *testing.T) {
	s, _, _, id := setup(t, false)
	s.archiveCacheTTL = 30 * time.Millisecond
	fill(t, s, id, 0, 1)
	_, err := s.ArchiveMessages(id, "#a", "txt", 0, 0, 1)
	check(t, err)
	c := &s.archiveCache
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); {
		c.mu.Lock()
		empty := len(c.entries) == 0 && c.timer == nil
		c.mu.Unlock()
		if empty {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("idle archive was not released")
}

func TestArchiveCacheLRUAndReset(t *testing.T) {
	s, _, _, _ := setup(t, false)
	dir := t.TempDir()
	for _, name := range []string{"a", "b", "c"} {
		check(t, os.WriteFile(filepath.Join(dir, name+".txt"), []byte(name), 0600))
	}
	for _, name := range []string{"a", "b", "a", "c"} {
		stem := filepath.Join(dir, name)
		_, _, err := s.readArchive(stem, stem+".txt")
		check(t, err)
	}
	c := &s.archiveCache
	c.mu.Lock()
	var paths []string
	for _, entry := range c.entries {
		paths = append(paths, filepath.Base(entry.path))
	}
	c.mu.Unlock()
	if strings.Join(paths, ",") != "a.txt,c.txt" {
		t.Fatal(paths)
	}
	check(t, s.Reset())
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.entries) != 0 || c.timer != nil {
		t.Fatal("reset retained archive data or timer")
	}
}

func TestUnloadArchive(t *testing.T) {
	s, _, _, id := setup(t, false)
	if s.archiveCacheTTL != 15*time.Minute {
		t.Fatal(s.archiveCacheTTL)
	}
	stem, err := s.archiveStem(id, "#a")
	check(t, err)
	fill(t, s, id, 0, 1)
	check(t, rotateArchive(stem, 10))
	fill(t, s, id, 1, 2)
	other, err := s.archiveStem(id, "#a.1")
	check(t, err)
	_, err = appendArchive(other+".txt", "other\n")
	check(t, err)
	read := func(target, tier string) {
		t.Helper()
		_, err := s.ArchiveMessages(id, target, tier, 1, 0, 1)
		check(t, err)
	}
	expect := func(paths ...string) {
		t.Helper()
		c := &s.archiveCache
		c.mu.Lock()
		defer c.mu.Unlock()
		if len(c.entries) != len(paths) || (c.timer == nil) != (len(paths) == 0) {
			t.Fatalf("got %d entries, timer %v, want %v", len(c.entries), c.timer != nil, paths)
		}
		for i, path := range paths {
			if c.entries[i].path != path {
				t.Fatalf("got %s, want %s", c.entries[i].path, path)
			}
		}
	}
	read("#a", "txt")
	c := &s.archiveCache
	c.mu.Lock()
	c.entries[0].expires = time.Now().Add(time.Minute)
	c.mu.Unlock()
	before := time.Now()
	read("#a", "txt")
	c.mu.Lock()
	expires := c.entries[0].expires
	c.mu.Unlock()
	if expires.Before(before.Add(15 * time.Minute)) {
		t.Fatal("cache hit did not refresh the idle deadline")
	}
	read("#a", "gz")
	expect(stem+".txt", deepArchive(stem, 1))
	check(t, s.UnloadArchive(id, "#A"))
	expect()
	read("#a", "gz")
	read("#a.1", "txt")
	check(t, s.UnloadArchive(id, "#a"))
	expect(other + ".txt")
	s.ClearArchiveCache()
	expect()
	read("#a", "txt")
	expect(stem + ".txt")
}

func TestSweepSpilloverArchives(t *testing.T) {
	s, d, _, id := setup(t, true)
	stem, err := s.archiveStem(id, "#chat")
	check(t, err)
	cutoff := time.Now().Add(-day).Truncate(time.Second)
	now := cutoff.Add(day)
	old := cutoff.Add(-time.Hour)
	expired := "[" + old.Format(logTime) + "] old\n"
	keep := "[" + cutoff.Format(logTime) + "] boundary\r\nhand-edited line"
	active := stem + ".txt"
	rotated := deepArchive(stem, 1)
	recent := deepArchive(stem, 2)
	manual := filepath.Join(s.ChatlogDir, "manual.txt")
	other := filepath.Join(s.ChatlogDir, "archive", "other")
	stale := filepath.Join(other, "stale.txt")
	allOld := stem + "-old.txt"
	check(t, os.MkdirAll(other, 0755))
	_, err = appendArchive(active, expired)
	check(t, err)
	check(t, rotateArchive(stem, 2))
	_, err = appendArchive(active, expired+keep)
	check(t, err)
	for path, data := range map[string]string{manual: expired, stale: keep, allOld: expired, recent: "recent", stem + ".other.gz": "unrelated"} {
		check(t, os.WriteFile(path, []byte(data), 0600))
	}
	for _, path := range []string{manual, stale, rotated, stem + ".other.gz"} {
		check(t, os.Chtimes(path, old, old))
	}
	check(t, os.Chtimes(recent, cutoff, cutoff))
	assertText := func(path, want string) {
		t.Helper()
		got, err := os.ReadFile(path)
		check(t, err)
		if string(got) != want {
			t.Fatalf("%s: got %q, want %q", path, got, want)
		}
	}
	_, err = d.UpdateSettings(patch(t, `{"chatRetentionDays":1}`))
	check(t, err)
	check(t, s.Sweep(t.Context(), now))
	assertText(active, expired+keep)
	assertText(stale, keep)
	if gunzip(t, rotated) != expired {
		t.Fatal("auto-clear changed a compressed archive without opt-in")
	}
	for _, path := range []string{active, rotated} {
		_, _, err := s.readArchive(stem, path)
		check(t, err)
	}
	_, err = d.UpdateSettings(patch(t, `{"chatRetentionIncludeArchives":true,"chatRetentionDays":0}`))
	check(t, err)
	check(t, s.Sweep(t.Context(), now))
	assertText(active, expired+keep)
	_, err = d.UpdateSettings(patch(t, `{"chatRetentionDays":1}`))
	check(t, err)
	check(t, s.Sweep(t.Context(), now))
	assertText(active, keep)
	assertText(manual, expired)
	assertText(recent, "recent")
	assertText(stem+".other.gz", "unrelated")
	for _, path := range []string{rotated, allOld, other} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("expected %s to be removed, got %v", path, err)
		}
	}
	c := &s.archiveCache
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.entries) != 0 || c.timer != nil {
		t.Fatal("changed archives still cached")
	}
}
