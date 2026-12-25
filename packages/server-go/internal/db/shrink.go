package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

const (
	// Smaller gaps are not worth the writes, because new rows fill them again.
	shrinkMinBytes = 50 << 20
	// Deleted packs stay in the search index until it is merged, and SQLite does
	// not count them as free. A clean index takes three to four bytes per
	// character of text, so more than indexRatio means leftovers.
	indexRatio = 5
	// Pages per step. Each step blocks chat for a fraction of a second.
	mergePages, freePages = 200, 500
)

// allowShrinking converts a database from before v1.2.14 so that Shrink can
// return free pages to the file system. The conversion rewrites the file once
// and is atomic. Without enough disk space it waits for the next start.
func (d *DB) allowShrinking(path string) error {
	var mode int
	if err := d.sql.QueryRow("PRAGMA auto_vacuum").Scan(&mode); err != nil || mode == 2 {
		return err
	}
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	var disk syscall.Statfs_t
	if err = syscall.Statfs(dir, &disk); err != nil {
		return err
	}
	// The temporary copy and the write-ahead log both hold the whole database.
	if free, need := disk.Bavail*uint64(disk.Bsize), 3*uint64(info.Size()); free < need {
		return fmt.Errorf("needs %d MB of free disk space, has %d MB", need>>20, free>>20)
	}
	slog.Info("Converting the database once so that it can shrink", "sizeMB", info.Size()>>20)
	start := time.Now()
	// Keep the copy on disk instead of in memory, and next to the database.
	_, err = d.sql.Exec("PRAGMA temp_store=FILE; PRAGMA temp_store_directory='" + strings.ReplaceAll(dir, "'", "''") +
		"'; PRAGMA auto_vacuum=INCREMENTAL; VACUUM")
	_, reset := d.sql.Exec("PRAGMA temp_store_directory=''; PRAGMA temp_store=MEMORY; PRAGMA wal_checkpoint(TRUNCATE)")
	if err = errors.Join(err, reset); err == nil {
		slog.Info("Database converted", "elapsed", time.Since(start).Round(time.Millisecond))
	}
	return err
}

// RequestShrink asks Maintain to look for unused space soon.
func (d *DB) RequestShrink() {
	select {
	case d.shrink <- struct{}{}:
	default:
	}
}

// Maintain shrinks the database once a day and on request, until ctx ends.
func (d *DB) Maintain(ctx context.Context) {
	timer := time.NewTimer(10 * time.Minute)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-d.shrink:
		case <-timer.C:
			timer.Reset(24 * time.Hour)
		}
		if err := d.Shrink(ctx, shrinkMinBytes, time.Second); err != nil && ctx.Err() == nil {
			slog.Warn("Cannot shrink the database", "error", err)
		}
	}
}

// usage returns the size of the database and an estimate of its unused part.
func (d *DB) usage() (size, unused int64, err error) {
	var free, index, text int64
	err = d.searcher.QueryRow(`SELECT page_count*page_size, freelist_count*page_size,
 (SELECT COALESCE(SUM(LENGTH(block)),0) FROM pack_search_data),
 (SELECT COALESCE(SUM(LENGTH(filename)+LENGTH(bot)+LENGTH(channel)),0) FROM channel_packs)
 FROM pragma_page_count, pragma_page_size, pragma_freelist_count`).Scan(&size, &free, &index, &text)
	return size, free + max(0, index-indexRatio*text), err
}

// Shrink returns unused space to the file system if there are at least
// minBytes, and a quarter of the file. It works in small steps with a pause
// after each, so that chat goes on.
func (d *DB) Shrink(ctx context.Context, minBytes int64, pause time.Duration) error {
	var mode int
	if err := d.searcher.QueryRow("PRAGMA auto_vacuum").Scan(&mode); err != nil || mode != 2 {
		return err
	}
	size, unused, err := d.usage()
	if err != nil || unused < minBytes || unused < size/4 {
		return err
	}
	slog.Info("Shrinking the database", "sizeMB", size>>20, "unusedMB", unused>>20)
	wait := func() error {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(pause):
			return nil
		}
	}
	// A negative count starts a merge of the whole search index, positive ones
	// continue it. New packs can add work, so limit the steps.
	pages := -mergePages
	for range 10 + 2*size/4096/mergePages {
		more, err := d.mergeIndex(pages)
		if err != nil {
			return err
		}
		if !more {
			break
		}
		pages = mergePages
		if err = wait(); err != nil {
			return err
		}
	}
	var free int
	if err = d.sql.QueryRow("PRAGMA freelist_count").Scan(&free); err != nil {
		return err
	}
	// Chat keeps adding and deleting rows, so the count may never reach zero.
	for range (free + freePages - 1) / freePages {
		// The statement frees one page for each step, so read it to the end.
		if _, err := list(d.sql, func(scanner) (int, error) { return 0, nil }, fmt.Sprintf("PRAGMA incremental_vacuum(%d)", freePages)); err != nil {
			return err
		}
		if err := wait(); err != nil {
			return err
		}
	}
	size, _, err = d.usage()
	slog.Info("Database shrunk", "sizeMB", size>>20)
	return err
}

// mergeIndex reports whether there was anything left to merge.
func (d *DB) mergeIndex(pages int) (more bool, err error) {
	err = d.transaction(func(tx *sql.Tx) error {
		var before, after int64
		if err := tx.QueryRow("SELECT total_changes()").Scan(&before); err != nil {
			return err
		}
		if _, err := tx.Exec("INSERT INTO pack_search(pack_search,rank) VALUES('merge',?)", pages); err != nil {
			return err
		}
		if err := tx.QueryRow("SELECT total_changes()").Scan(&after); err != nil {
			return err
		}
		more = after-before >= 2 // The command itself counts as one change.
		return nil
	})
	return more, err
}
