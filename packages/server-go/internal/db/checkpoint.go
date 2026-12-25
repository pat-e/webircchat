package db

import (
	"context"
	"log/slog"
	"time"
)

const (
	checkpointInterval = 2 * time.Minute
	// The writer checkpoints by itself only after this many pages (32 MB), when
	// the background cannot keep up. journal_size_limit in schema.sql matches it.
	autoCheckpoint = 8000
	// From half of that on, the background checkpoints more often and may hold up
	// the writer for a moment.
	restartPages = autoCheckpoint / 2
)

// KeepCheckpointed moves the write-ahead log into the database in the
// background until ctx ends, so that chat does not wait for the disk to sync.
func (d *DB) KeepCheckpointed(ctx context.Context) {
	timer := time.NewTimer(checkpointInterval)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		pages, err := d.checkpoint(ctx)
		if err != nil && ctx.Err() == nil {
			slog.Warn("Cannot checkpoint the database", "error", err)
		}
		if pages >= restartPages {
			timer.Reset(checkpointInterval / 4)
		} else {
			timer.Reset(checkpointInterval)
		}
	}
}

// checkpoint returns how many pages the log had. After a complete PASSIVE
// checkpoint the next write starts the log over. Messages that arrive meanwhile
// can prevent that forever, so a long log gets a RESTART, which blocks the
// writer. It is short because almost everything has been copied and synced.
func (d *DB) checkpoint(ctx context.Context) (int, error) {
	run := func(mode string) (pages, copied int, err error) {
		var busy int
		err = d.checkpointer.QueryRowContext(ctx, "PRAGMA wal_checkpoint("+mode+")").Scan(&busy, &pages, &copied)
		return pages, copied, err
	}
	pages, copied, err := run("PASSIVE")
	if err == nil && copied < pages && pages >= restartPages {
		_, _, err = run("RESTART")
	}
	return pages, err
}
