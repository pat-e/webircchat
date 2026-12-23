package main

import (
	"context"
	"testing"
	"testing/synctest"
	"time"
)

func TestEvery(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		start := time.Now()
		var runs []time.Duration
		done := make(chan struct{})
		go func() {
			defer close(done)
			every(ctx, time.Minute, time.Hour, func() { runs = append(runs, time.Since(start)) })
		}()
		time.Sleep(2*time.Hour + 30*time.Minute)
		cancel()
		<-done
		if len(runs) != 3 || runs[0] != time.Minute || runs[2] != 2*time.Hour+time.Minute {
			t.Fatal(runs)
		}
	})
}
