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
	shrinkMinBytes = 10 << 20
	// Pages per step. Each step blocks chat for a fraction of a second.
	freePages = 500
)

// compact rewrites the database without its unused pages. It does so if force is
// set, or once for a database from before v1.2.14, so that Shrink can return free
// pages to the file system. The rewrite is atomic. Without enough disk space, an
// old database waits for the next start and a newer one for Shrink.
func (d *DB) compact(force bool) error {
	var mode int
	if err := d.sql.QueryRow("PRAGMA auto_vacuum").Scan(&mode); err != nil || mode == 2 && !force {
		return err
	}
	size, unused, err := usage(d.sql)
	if err != nil {
		return err
	}
	dir := filepath.Dir(d.path)
	var disk syscall.Statfs_t
	if err = syscall.Statfs(dir, &disk); err != nil {
		return err
	}
	// The temporary copy and the write-ahead log both hold the whole database.
	if free, need := disk.Bavail*uint64(disk.Bsize), 3*uint64(size-unused); free < need {
		return fmt.Errorf("needs %d MB of free disk space, has %d MB", need>>20, free>>20)
	}
	start := time.Now()
	// Keep the copy on disk instead of in memory, and next to the database.
	_, err = d.sql.Exec("PRAGMA temp_store=FILE; PRAGMA temp_store_directory='" + strings.ReplaceAll(dir, "'", "''") +
		"'; PRAGMA auto_vacuum=INCREMENTAL; VACUUM")
	_, reset := d.sql.Exec("PRAGMA temp_store_directory=''; PRAGMA temp_store=MEMORY; PRAGMA wal_checkpoint(TRUNCATE)")
	if err = errors.Join(err, reset); err != nil {
		return err
	}
	info, err := os.Stat(d.path)
	if err == nil {
		slog.Info("Database compacted", "beforeMB", size>>20, "afterMB", info.Size()>>20, "elapsed", time.Since(start).Round(time.Millisecond))
	}
	return err
}

// Maintain shrinks the database once a day until ctx ends.
func (d *DB) Maintain(ctx context.Context) {
	timer := time.NewTimer(10 * time.Minute)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			timer.Reset(24 * time.Hour)
		}
		if err := d.Shrink(ctx, shrinkMinBytes, time.Second); err != nil && ctx.Err() == nil {
			slog.Warn("Cannot shrink the database", "error", err)
		}
	}
}

// usage returns the size of the database and of its unused part.
func usage(from *sql.DB) (size, unused int64, err error) {
	err = from.QueryRow(`SELECT page_count*page_size, freelist_count*page_size
 FROM pragma_page_count, pragma_page_size, pragma_freelist_count`).Scan(&size, &unused)
	return size, unused, err
}

// Shrink returns unused space to the file system if there are at least
// minBytes, and a quarter of the file. It works in small steps with a pause
// after each, so that chat goes on.
func (d *DB) Shrink(ctx context.Context, minBytes int64, pause time.Duration) error {
	var mode int
	if err := d.reader.QueryRow("PRAGMA auto_vacuum").Scan(&mode); err != nil || mode != 2 {
		return err
	}
	size, unused, err := usage(d.reader)
	if err != nil || unused < minBytes || unused < size/4 {
		return err
	}
	slog.Info("Shrinking the database", "sizeMB", size>>20, "unusedMB", unused>>20)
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
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(pause):
		}
	}
	size, _, err = usage(d.reader)
	slog.Info("Database shrunk", "sizeMB", size>>20)
	return err
}
