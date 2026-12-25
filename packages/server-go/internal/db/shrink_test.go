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
	if len(files) != 1 {
		t.Fatal(files)
	}
}

func TestShrink(t *testing.T) {
	t.Parallel()
	c := conf(t)
	d := open(t, c)
	n := network(t, d)
	const total = 4000
	var batch []models.Message
	for i := range total {
		batch = append(batch, models.Message{NetworkID: n.ID, Target: fmt.Sprintf("#%d", i%10), DetectedPacks: []models.Pack{{Bot: "Bot", PackNumber: i, Filename: fmt.Sprintf("%x.%x.1080p.WEB.x264-GRP.mkv", i*7919, i*104729)}}})
	}
	_, err := d.insertMessages(batch)
	check(t, err)
	_, err = d.sql.Exec("DELETE FROM messages")
	check(t, err)
	check(t, d.Shrink(t.Context(), 0, 0))
	full, unused, err := d.usage()
	check(t, err)
	if unused > full/10 {
		t.Fatal("a clean database counts as unused", unused, full)
	}
	for ch := 1; ch < 10; ch++ {
		_, err = d.DropPacks(PackFacet{NetworkID: n.ID, Channel: fmt.Sprintf("#%d", ch), Bot: "Bot"}, "", total)
		check(t, err)
	}
	size, unused, err := d.usage()
	check(t, err)
	check(t, d.Shrink(t.Context(), unused+1, 0))
	if same, _, err := d.usage(); err != nil || same != size {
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
			addPacks(t, d, n.ID, "#new", "New", added, "new.zip")
		}
	}
	_, err = d.sql.Exec("PRAGMA wal_checkpoint(TRUNCATE)")
	check(t, err)
	info, err := os.Stat(filepath.Join(c.ConfigDir, "webircchat.db"))
	check(t, err)
	if added == 0 || info.Size() > full/3 {
		t.Fatalf("%d of %d bytes left, %d packs added", info.Size(), full, added)
	}
	if count, err := d.PackCount(); err != nil || count != total/10+added {
		t.Fatal(count, err)
	}
	integrity(t, d)
	if got := pragma(t, d, "integrity_check"); got != "ok" {
		t.Fatal(got)
	}
}
