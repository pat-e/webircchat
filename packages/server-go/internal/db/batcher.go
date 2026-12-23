package db

import (
	"errors"
	"log/slog"
	"sync"
	"time"

	"webircchat/internal/models"
)

const (
	BatchInterval = 200 * time.Millisecond
	BatchSize     = 50
)

var ErrBatcherClosed = errors.New("message batcher is closed")

// MessageBatcher groups messages and their pack updates into one transaction
// per BatchInterval or BatchSize, whichever comes first. The committed callback
// receives messages in order with their database IDs. It runs during a flush,
// so it must not call Add, Flush or Close.
type MessageBatcher struct {
	db        *DB
	committed func([]models.Message)
	// flushing serializes writes and callbacks. Always take it before mu.
	flushing sync.Mutex
	mu       sync.Mutex
	pending  []models.Message
	timer    *time.Timer
	closed   bool
}

func (d *DB) NewMessageBatcher(committed func([]models.Message)) *MessageBatcher {
	return &MessageBatcher{db: d, committed: committed}
}

// Add buffers a message. The caller that fills a batch writes it, which slows
// producers down to the speed of the database instead of growing the buffer.
func (b *MessageBatcher) Add(m models.Message) error {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return ErrBatcherClosed
	}
	b.pending = append(b.pending, m)
	full := len(b.pending) >= BatchSize
	if b.timer == nil {
		b.timer = time.AfterFunc(BatchInterval, func() {
			if err := b.Flush(); err != nil {
				slog.Error("Cannot save messages", "error", err)
			}
		})
	}
	b.mu.Unlock()
	if full {
		return b.Flush()
	}
	return nil
}

// Flush returns after everything added before the call is committed.
func (b *MessageBatcher) Flush() error {
	return b.Exclusive(func() error { return nil })
}

// Exclusive flushes, then runs fn while no message can be committed. Messages
// added meanwhile wait, so fn can read and delete history without losing any.
// Like the committed callback, fn must not use the batcher.
func (b *MessageBatcher) Exclusive(fn func() error) error {
	b.flushing.Lock()
	defer b.flushing.Unlock()
	if err := b.flush(); err != nil {
		return err
	}
	return fn()
}

func (b *MessageBatcher) flush() error {
	b.mu.Lock()
	batch := b.pending
	b.pending = nil
	if b.timer != nil {
		b.timer.Stop()
		b.timer = nil
	}
	b.mu.Unlock()
	if len(batch) == 0 {
		return nil
	}
	saved, err := b.db.SaveMessagesBatch(batch)
	if err != nil {
		// One bad row, such as a message for a deleted network, must not lose
		// the rest of the batch.
		var failures []error
		saved = saved[:0]
		for _, m := range batch {
			m, err := b.db.Message(m)
			if err != nil {
				failures = append(failures, err)
				continue
			}
			saved = append(saved, m)
		}
		err = errors.Join(failures...)
		if len(saved) > 0 && b.committed != nil {
			b.committed(saved)
		}
		return err
	}
	if b.committed != nil {
		b.committed(saved)
	}
	return nil
}

// Close rejects new messages and writes the buffered ones.
func (b *MessageBatcher) Close() error {
	b.mu.Lock()
	b.closed = true
	b.mu.Unlock()
	return b.Flush()
}
