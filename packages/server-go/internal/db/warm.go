package db

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"time"
)

const (
	warmInterval = time.Minute
	maxWarmBytes = 4 << 30
	warmChunk    = 1 << 20
)

// KeepWarm reads the database file at once and every minute until ctx ends, so
// that Linux keeps it in the page cache. Otherwise searches wait for thousands
// of disk seeks after other programs have used the memory. The first pass is
// sequential. Later ones only copy memory unless pages were evicted. It takes
// no database locks.
func (d *DB) KeepWarm(ctx context.Context) {
	ticker := time.NewTicker(warmInterval)
	defer ticker.Stop()
	previous := ""
	for {
		_, available := memory()
		start := time.Now()
		size, err := d.warm(ctx, available)
		if ctx.Err() != nil {
			return
		}
		status := "warm"
		if err != nil {
			status = err.Error()
		}
		if status != previous {
			if err != nil {
				slog.Warn("The database is not kept in memory", "reason", err, "sizeMB", size>>20, "availableMB", available>>20)
			} else {
				slog.Info("Keeping the database in the page cache", "sizeMB", size>>20, "elapsed", time.Since(start).Round(time.Millisecond))
			}
			previous = status
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

var (
	errWarmSize   = errors.New("the database is too large")
	errWarmMemory = errors.New("not enough free memory")
)

// warm returns the size of the database. Half of the available memory stays
// free for other programs. That amount already counts cached files as
// available, so a database that is in memory does not push itself out.
func (d *DB) warm(ctx context.Context, available uint64) (int64, error) {
	info, err := d.file.Stat()
	if err != nil {
		return 0, err
	}
	size := info.Size()
	switch {
	case size > maxWarmBytes:
		return size, errWarmSize
	case uint64(size) > available/2:
		return size, errWarmMemory
	}
	buffer := make([]byte, warmChunk)
	for offset := int64(0); offset < size; offset += warmChunk {
		if err := ctx.Err(); err != nil {
			return size, err
		}
		if _, err := d.file.ReadAt(buffer, offset); err != nil && !errors.Is(err, io.EOF) {
			return size, err
		}
	}
	return size, nil
}
