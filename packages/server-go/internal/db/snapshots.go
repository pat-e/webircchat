package db

import (
	"context"
	"log/slog"
	"time"

	"webircchat/internal/models"
)

// KeepSnapshots saves the pack index once a day at the time from the settings,
// until ctx ends. Close saves it as well.
func (d *DB) KeepSnapshots(ctx context.Context) {
	daily(ctx, d.rescheduled, d.Settings, func() {
		if err := d.SavePacks(); err != nil {
			slog.Error("Cannot save the pack index", "error", err)
		}
	})
}

// daily runs run at the time of day from the settings, and looks at them again
// when changed receives.
func daily(ctx context.Context, changed <-chan struct{}, settings func() models.Settings, run func()) {
	for {
		next := nextSnapshot(time.Now(), settings().PackSnapshotTime)
		// A timer does not notice when the clock is set or the host sleeps, so
		// compare with the clock at least once an hour.
		timer := time.NewTimer(min(time.Until(next), time.Hour))
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-changed:
			timer.Stop()
		case <-timer.C:
		}
		if settings().PackSnapshotEnabled && !time.Now().Before(next) {
			run()
		}
	}
}

// nextSnapshot returns the next time after now at which a clock in the zone of
// now shows clock, which is a valid "HH:MM".
func nextSnapshot(now time.Time, clock string) time.Time {
	at, _ := time.Parse("15:04", clock)
	for day := now.Day(); ; day++ {
		if next := time.Date(now.Year(), now.Month(), day, at.Hour(), at.Minute(), 0, 0, now.Location()); next.After(now) {
			return next
		}
	}
}
