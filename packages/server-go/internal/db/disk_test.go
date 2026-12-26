package db

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"webircchat/internal/config"
	"webircchat/internal/models"
)

func TestWriterCache(t *testing.T) {
	for configured, want := range map[int]int{0: 16, 1: 16, 16: 16, 100: 100, 256: 256, 900: 256} {
		if got := writerCache(configured); got != want {
			t.Errorf("%d: got %d", configured, got)
		}
	}
	c := conf(t)
	c.DBCacheMB = 64
	if got := pragma(t, open(t, c), "cache_size"); got != "-65536" {
		t.Fatal(got)
	}
}

func TestCheckpointKeepsTheLogShort(t *testing.T) {
	t.Parallel()
	c := conf(t)
	d := open(t, c)
	n := network(t, d)
	log := filepath.Join(c.ConfigDir, "webircchat.db-wal")
	fill := func() {
		for i := range 400 {
			_, err := d.Message(models.Message{NetworkID: n.ID, Target: "#a", Text: strings.Repeat(fmt.Sprintf("%x ", i*7919), 100)})
			check(t, err)
		}
	}
	fill()
	pages, err := d.checkpoint(t.Context())
	check(t, err)
	if pages < 400 {
		t.Fatal(pages)
	}
	before, err := os.Stat(log)
	check(t, err)
	for range 3 { // Each round starts the log over instead of extending it.
		fill()
		if pages, err = d.checkpoint(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	after, err := os.Stat(log)
	check(t, err)
	if after.Size() > 2*before.Size() {
		t.Fatal(before.Size(), after.Size())
	}
	// Chat goes on during a checkpoint, and every message survives.
	done := make(chan error, 1)
	go func() {
		for range 200 {
			var busy, pages, copied int
			if err := d.checkpointer.QueryRow("PRAGMA wal_checkpoint(RESTART)").Scan(&busy, &pages, &copied); err != nil {
				done <- err
				return
			}
		}
		done <- nil
	}()
	for i := range 200 {
		_, err := d.Message(models.Message{NetworkID: n.ID, Target: "#chat", Text: fmt.Sprint(i)})
		check(t, err)
		_, err = d.UpdateSettings(patch(t, fmt.Sprintf(`{"maxPerBot":%d}`, i+1)))
		check(t, err)
	}
	check(t, <-done)
	if rows, err := d.History(n.ID, "#chat", 1<<50, 500); err != nil || len(rows) != 200 {
		t.Fatal(len(rows), err)
	}
}

func TestReadsDoNotWaitForTheWriter(t *testing.T) {
	d := open(t, conf(t))
	n := network(t, d)
	_, err := d.Message(models.Message{NetworkID: n.ID, Target: "#a", Text: "hi", DetectedPacks: []models.Pack{{Bot: "Bot", PackNumber: 1, Filename: "file.zip"}}})
	check(t, err)
	tx, err := d.sql.Begin()
	check(t, err)
	defer tx.Rollback()
	d.mu.Lock() // A batch holds this while it writes.
	defer d.mu.Unlock()
	done := make(chan error, 1)
	go func() {
		history, err1 := d.History(n.ID, "#a", 1<<50, 10)
		_, err2 := d.Networks()
		_, err3 := d.Network(n.ID)
		_, err4 := d.Alerts()
		_, err5 := d.ActiveAlerts()
		_, err6 := d.Transfers()
		_, _, err7 := d.PackInfo(n.ID, "Bot", 1)
		_, err8 := d.LeftChannels(n.ID)
		_, err9 := d.BuffersBefore(1)
		_, err10 := d.QueueSaved()
		d.Settings()
		if len(history) != 1 {
			err1 = errors.Join(err1, errors.New("no history"))
		}
		done <- errors.Join(err1, err2, err3, err4, err5, err6, err7, err8, err9, err10, func() error { d.NickServSecrets(n.ID); return nil }())
	}()
	select {
	case err := <-done:
		check(t, err)
	case <-time.After(3 * time.Second):
		t.Fatal("a read waits for the writer")
	}
}

func TestRepeatedAnnouncements(t *testing.T) {
	t.Parallel()
	d := open(t, conf(t))
	n := network(t, d)
	start := time.Now().UnixMilli()
	hour := time.Hour.Milliseconds()
	announce := func(at int64, channel, name, size string) (updated int64) {
		t.Helper()
		_, err := d.Message(models.Message{NetworkID: n.ID, Target: channel, Timestamp: at, DetectedPacks: []models.Pack{{Bot: "Bot", PackNumber: 1, Filename: name, Size: size}}})
		check(t, err)
		found, err := d.Search("")
		check(t, err)
		if len(found) != 1 || found[0].Filename != name || found[0].Channel != channel || *found[0].Size != size {
			t.Fatal(found)
		}
		return found[0].UpdatedAt - start
	}
	for _, step := range []struct {
		hours               int64
		channel, name, size string
		want                int64
	}{
		{0, "#a", "one.zip", "1G", 0},
		{23, "#a", "one.zip", "1G", 0},
		{24, "#a", "one.zip", "1G", 24},
		{25, "#a", "one.zip", "2G", 25},
		{26, "#a", "two.zip", "2G", 26},
		{27, "#b", "two.zip", "2G", 27},
		{28, "#b", "two.zip", "2G", 27},
		{-30, "#b", "two.zip", "2G", -30}, // the clock was wrong before
	} {
		if got := announce(start+step.hours*hour, step.channel, step.name, step.size); got != step.want*hour {
			t.Errorf("%+v: got %d h", step, got/hour)
		}
	}
}

func TestPruningWaitsForSlack(t *testing.T) {
	t.Parallel()
	c := conf(t)
	c.History = 100
	d := open(t, c)
	n := network(t, d)
	calls := 0
	d.OnPrune = func(Pruned) error { calls++; return nil }
	for range 1000 {
		_, err := d.Message(models.Message{NetworkID: n.ID, Target: "#a", Type: "privmsg"})
		check(t, err)
	}
	if calls == 0 || calls > 20 {
		t.Fatal(calls)
	}
	if rows, err := d.History(n.ID, "#a", 1<<50, 5000); err != nil || len(rows) > 150 {
		t.Fatal(len(rows), err)
	}
}

func TestCheckpointOfNoiseWritesNothing(t *testing.T) {
	c := conf(t)
	d := open(t, c)
	n := network(t, d)
	files := func() string {
		t.Helper()
		_, err := d.checkpoint(t.Context())
		check(t, err)
		state := ""
		for _, suffix := range []string{"", "-wal", "-shm"} {
			path := filepath.Join(c.ConfigDir, "webircchat.db"+suffix)
			info, err := os.Stat(path)
			check(t, err)
			data, err := os.ReadFile(path)
			check(t, err)
			state += fmt.Sprintf("%s %x ", info.ModTime(), sha256.Sum256(data))
		}
		return state
	}
	files() // This one copies the network.
	before := files()
	_, err := d.SaveMessagesBatch([]models.Message{{NetworkID: n.ID, Target: "#a", IsAnnounce: true}, {NetworkID: n.ID, Target: "#a", Type: "join"}})
	check(t, err)
	if files() != before {
		t.Fatal("wrote to disk")
	}
}

func TestCloseTwice(t *testing.T) {
	d, err := Open(config.Config{ConfigDir: t.TempDir(), History: 10, Defaults: conf(t).Defaults})
	check(t, err)
	check(t, d.Close())
	check(t, d.Close())
}
