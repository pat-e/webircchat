package db

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"webircchat/internal/models"
)

func pragma(t *testing.T, d *DB, name string) (v string) {
	t.Helper()
	check(t, d.sql.QueryRow("PRAGMA "+name).Scan(&v))
	return v
}

func TestConvertsOldDatabaseOnce(t *testing.T) {
	c := conf(t)
	c.ConfigDir = filepath.Join(c.ConfigDir, "it's here")
	check(t, os.Mkdir(c.ConfigDir, 0755))
	path := filepath.Join(c.ConfigDir, "webircchat.db")
	old, err := sql.Open("sqlite", path)
	check(t, err)
	_, err = old.Exec(strings.Replace(schema, "auto_vacuum = INCREMENTAL", "auto_vacuum = NONE", 1) + "INSERT INTO settings VALUES('defaultNick','\"kept\"')")
	check(t, err)
	check(t, old.Close())
	for range 2 {
		d := open(t, c)
		if pragma(t, d, "auto_vacuum") != "2" || pragma(t, d, "temp_store") != "2" || pragma(t, d, "journal_mode") != "wal" || pragma(t, d, "integrity_check") != "ok" || d.Settings().DefaultNick != "kept" {
			t.Fatal(pragma(t, d, "auto_vacuum"), pragma(t, d, "temp_store"), d.Settings().DefaultNick)
		}
		check(t, d.Close())
	}
	files, err := os.ReadDir(c.ConfigDir)
	check(t, err)
	if len(files) != 2 { // The database and the pack index.
		t.Fatal(files)
	}
}

func TestShrink(t *testing.T) {
	t.Parallel()
	c := conf(t)
	c.History = 1 << 20
	d := open(t, c)
	n := network(t, d)
	const total = 4000
	batch := make([]models.Message, total)
	for i := range batch {
		batch[i] = models.Message{NetworkID: n.ID, Target: fmt.Sprintf("#%d", i%10), Text: strings.Repeat(fmt.Sprintf("%x ", i*7919), 30)}
	}
	_, err := d.SaveMessagesBatch(batch)
	check(t, err)
	full, unused, err := usage(d.reader)
	check(t, err)
	if unused > full/10 {
		t.Fatal("a clean database counts as unused", unused, full)
	}
	_, err = d.sql.Exec("DELETE FROM messages WHERE target != '#0'")
	check(t, err)
	size, unused, err := usage(d.reader)
	check(t, err)
	check(t, d.Shrink(t.Context(), unused+1, 0))
	if same, _, err := usage(d.reader); err != nil || same != size {
		t.Fatal("shrunk below the threshold", same, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err = d.Shrink(ctx, 0, time.Hour); err != context.Canceled {
		t.Fatal(err)
	}
	// Chat goes on between the steps.
	done := make(chan error)
	go func() { done <- d.Shrink(t.Context(), 0, time.Millisecond) }()
	added := 0
	for running := true; running; {
		select {
		case err := <-done:
			check(t, err)
			running = false
		default:
			added++
			_, err := d.Message(models.Message{NetworkID: n.ID, Target: "#new"})
			check(t, err)
		}
	}
	_, err = d.sql.Exec("PRAGMA wal_checkpoint(TRUNCATE)")
	check(t, err)
	info, err := os.Stat(filepath.Join(c.ConfigDir, "webircchat.db"))
	check(t, err)
	if added == 0 || info.Size() > full/3 {
		t.Fatalf("%d of %d bytes left, %d messages added", info.Size(), full, added)
	}
	if got := rows(t, d, "messages"); got != total/10+added {
		t.Fatal(got)
	}
	if got := pragma(t, d, "integrity_check"); got != "ok" {
		t.Fatal(got)
	}
}
