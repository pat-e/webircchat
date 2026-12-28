package irc

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"webircchat/internal/models"
	"webircchat/internal/packs"
)

// configFiles returns the state of the database files and the pack snapshot.
func configFiles(t *testing.T, dir string) string {
	t.Helper()
	state := ""
	for _, name := range []string{"webircchat.db", "webircchat.db-wal", "webircchat.db-shm", packs.FileName} {
		path := filepath.Join(dir, name)
		info, err := os.Stat(path)
		check(t, err)
		data, err := os.ReadFile(path)
		check(t, err)
		state += fmt.Sprintf("%s %d %s %x\n", name, info.Size(), info.ModTime(), sha256.Sum256(data))
	}
	return state
}

func TestNoiseDoesNotWriteToDisk(t *testing.T) {
	dir := t.TempDir()
	s, d, f, id := setupIn(t, dir, true)
	check(t, s.Log(id, "#xdcc", "privmsg", "bob", "human"))
	check(t, s.batch.Flush())
	check(t, d.SavePacks())
	f.take()
	before := configFiles(t, dir)
	const announces = 6000
	kinds := []string{"join", "part", "quit", "nick"}
	for i := range announces {
		check(t, s.Log(id, "#xdcc", "privmsg", fmt.Sprint("Bot", i%10), fmt.Sprintf("#%d  5x [1.5G] Series.S01E%d.1080p.mkv", i/10+1, i)))
		check(t, s.Log(id, "#xdcc", kinds[i%4], fmt.Sprint("user", i), "event"))
	}
	check(t, s.batch.Flush())
	// Reading must not write either.
	rows, err := s.History(id, "#xdcc", 1<<50, 500)
	check(t, err)
	if len(rows) != 201 || rows[0].Text != "human" || rows[200].Type != "nick" {
		t.Fatal(len(rows), rows[0])
	}
	found, err := d.Search("series 1080p")
	check(t, err)
	if count, _ := d.PackCount(); count != announces || len(found) == 0 {
		t.Fatal(count, len(found))
	}
	if after := configFiles(t, dir); after != before {
		t.Fatalf("wrote to disk\n%s\n%s", before, after)
	}
	// Every message was still delivered, in order.
	events, _ := f.take()
	messages := 0
	last := int64(0)
	for _, e := range events {
		if text, ok := strings.CutPrefix(e, "message "); ok {
			var id int64
			if _, err := fmt.Sscanf(text, `{"id":%d,`, &id); err != nil || id <= last {
				t.Fatal(err, last, text)
			}
			last = id
			messages++
		}
	}
	if messages != 2*announces {
		t.Fatal(messages)
	}
	if b := buffer(t, s, id, "#xdcc"); b.AnnounceUnread != 100 || b.Unread != 101 || b.Mentions != 0 {
		t.Fatal(b.Unread, b.AnnounceUnread, b.Mentions)
	}
	// The measurement does notice a write.
	check(t, s.Log(id, "#xdcc", "privmsg", "bob", "human"))
	check(t, s.batch.Flush())
	if configFiles(t, dir) == before {
		t.Fatal("chat was not saved")
	}
}

func TestSweepAndClearIncludeNoise(t *testing.T) {
	s, d, _, id := setup(t, true)
	_, err := d.UpdateSettings(patch(t, `{"chatRetentionDays":1,"chatlogExcludeAnnounces":false}`))
	check(t, err)
	for _, target := range []string{"#a", "#b"} {
		check(t, s.Log(id, target, "privmsg", "Bot", announcement))
		check(t, s.Log(id, target, "join", "carol", "join"))
	}
	check(t, s.batch.Flush())
	result, err := s.Clear(id, "#A", nil)
	check(t, err)
	if text := read(t, result.Path); result.MessageCount != 2 || !strings.Contains(text, "<Bot> "+announcement) || !strings.Contains(text, "--- carol: join") {
		t.Fatal(result, text)
	}
	if got := texts(t, d, id, "#a"); !strings.HasPrefix(got, clearedNotice) || strings.Contains(got, "|") {
		t.Fatal(got)
	}
	check(t, s.Sweep(t.Context(), time.Now().Add(2*day)))
	if got := texts(t, d, id, "#b"); got != "" {
		t.Fatal(got)
	}
	if got := counters(t, s, id, "#b"); got != [3]int{} {
		t.Fatal(got)
	}
	// The notice of the cleared chat gets no file.
	if exported := files(t, s); len(exported) != 2 {
		t.Fatal(exported)
	}
}

func TestRemovalAnnounces(t *testing.T) {
	dir := t.TempDir()
	s, d, _, id := setupIn(t, dir, true)
	for _, bot := range []string{"Bot", "Other"} {
		for n := range 5 {
			check(t, s.Log(id, "#xdcc", "privmsg", bot, fmt.Sprintf("#%d  5x [1.5G] %s.File.%d.mkv", n+1, bot, n+1)))
		}
	}
	check(t, s.batch.Flush())
	check(t, d.SavePacks())
	before := configFiles(t, dir)
	lines := []string{
		"\x0304removed\x0f - \x02#1\x02 - Bot.File.1.mkv (file deleted)", "Removed Pack 2 [Bot.File.2.mkv]", "me: [Pack 3] removed",
		"removed - 176 packs (files deleted)", "removed - 1 pack (file deleted)", "removed - #99 - me.mkv (file deleted)",
	}
	for _, line := range lines {
		check(t, s.Log(id, "#xdcc", "privmsg", "bOT", line))
	}
	check(t, s.batch.Flush())
	for _, bot := range []string{"Bot", "Other"} {
		for n := 1; n <= 5; n++ {
			if _, _, err := d.PackInfo(id, bot, n); (err == nil) != (bot == "Other" || n > 3) {
				t.Error(bot, n, err)
			}
		}
	}
	if after := configFiles(t, dir); after != before {
		t.Fatalf("wrote to disk\n%s\n%s", before, after)
	}
	if b := buffer(t, s, id, "#xdcc"); b.AnnounceUnread != b.Unread || b.Mentions != 0 {
		t.Fatal(b.Unread, b.AnnounceUnread, b.Mentions)
	}
	rows, err := s.History(id, "#xdcc", 1<<50, 100)
	check(t, err)
	if len(rows) != 10+len(lines) {
		t.Fatal(len(rows))
	}
	rows, err = s.FilteredHistory(id, "#xdcc", 1<<50, 100, models.HistoryFilter{HideAnnounces: true})
	check(t, err)
	if len(rows) != 0 {
		t.Fatal(rows)
	}
	// Chat about a removal, and a private message, change nothing.
	check(t, s.Log(id, "#xdcc", "privmsg", "Other", "I removed #1 from my list"))
	check(t, s.Log(id, "Other", "privmsg", "Other", "removed - #1 - file.mkv"))
	check(t, s.batch.Flush())
	if _, _, err := d.PackInfo(id, "Other", 1); err != nil {
		t.Fatal(err)
	}
}
