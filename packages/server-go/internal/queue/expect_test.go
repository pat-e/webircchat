package queue

import (
	"fmt"
	"testing"
	"time"
)

func TestExpectedChannelRequest(t *testing.T) {
	f, b := ready(t)
	f.ExpectChannelRequest(f.net, "Announcer", "My File.bin")
	f.ExpectChannelRequest("other", "", "other.bin")
	f.ExpectChannelRequest(f.net, "", "") // Matches nothing.
	rejected := func(name string) {
		t.Helper()
		b.offer("SEND", name, 3)
		offers := f.Offers()
		if len(offers) != 1 {
			t.Fatal(name, offers, f.Transfers())
		}
		check(t, f.Reject(offers[0].ID))
	}
	rejected("unrelated.bin")
	rejected("other.bin")
	b.offer("SEND", "my_file.BIN", 3)
	items := f.Transfers()
	if len(items) != 1 || items[0].Bot != "BOT" || items[0].PackNumber != 0 || len(f.Offers()) != 0 {
		t.Fatal(items, f.Offers())
	}
	_, err := b.accept().Write([]byte("abc"))
	check(t, err)
	if v := f.reach(items[0].ID, "completed"); content(t, *v.LocalPath) != "abc" {
		t.Fatal(v)
	}
	rejected("my_file.BIN") // Used up.

	// Without a filename, the bot decides.
	f.ExpectChannelRequest(f.net, "Someone", "")
	rejected("any.bin")
	f.ExpectChannelRequest(f.net, "bot", "")
	b.offer("SEND", "any.bin", 3)
	if items = f.Transfers(); len(items) != 2 || len(f.Offers()) != 0 {
		t.Fatal(items)
	}
	b.accept().Write([]byte("abc"))
	f.reach(items[1].ID, "completed")

	// Offers carry a sanitized name.
	f.ExpectChannelRequest(f.net, "", "What?.bin")
	b.offer("SEND", "What.bin", 3)
	if items = f.Transfers(); len(items) != 3 || len(f.Offers()) != 0 {
		t.Fatal(items)
	}

	f.ExpectChannelRequest(f.net, "Bot", "unsent.bin")()
	f.mu.Lock()
	left := len(f.expected)
	f.mu.Unlock()
	if left != 2 { // other.bin and Someone.
		t.Fatal(left)
	}
}

func TestExpectedChannelRequestExpires(t *testing.T) {
	f, b := ready(t)
	remaining := func() time.Duration {
		f.mu.Lock()
		defer f.mu.Unlock()
		return time.Until(f.expected[len(f.expected)-1].until)
	}
	f.settings(map[string]any{"requestTimeoutSec": 5})
	f.ExpectChannelRequest(f.net, "Bot", "late.bin")
	if d := remaining(); d <= 80*time.Second || d > 90*time.Second {
		t.Fatal(d)
	}
	f.mu.Lock()
	f.expected[0].until = time.Now()
	f.mu.Unlock()
	b.offer("SEND", "late.bin", 3)
	f.mu.Lock()
	left := len(f.expected)
	f.mu.Unlock()
	if len(f.Offers()) != 1 || len(f.Transfers()) != 0 || left != 0 {
		t.Fatal(f.Offers(), f.Transfers(), left)
	}

	f.settings(map[string]any{"requestTimeoutSec": 300})
	for i := range maxExpectations + 5 {
		f.ExpectChannelRequest(f.net, "Bot", fmt.Sprint(i))
	}
	if d := remaining(); d <= 280*time.Second {
		t.Fatal(d)
	}
	f.mu.Lock()
	count, first := len(f.expected), f.expected[0].filename
	f.mu.Unlock()
	if count != maxExpectations || first != "5" {
		t.Fatal(count, first)
	}
	check(t, f.RemoveNetwork(f.net))
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.expected) != 0 {
		t.Fatal(f.expected)
	}
}

func TestExpectedChannelRequestPolicies(t *testing.T) {
	f, b := ready(t)
	f.settings(map[string]any{"autoAcceptPolicy": "prompt"})
	f.ExpectChannelRequest(f.net, "Bot", "a.bin")
	b.offer("SEND", "a.bin", 3)
	if len(f.Offers()) != 1 || len(f.Transfers()) != 0 {
		t.Fatal(f.Offers(), f.Transfers())
	}
	f.settings(map[string]any{"autoAcceptPolicy": "all"})
	b.offer("SEND", "b.bin", 3)
	if len(f.Offers()) != 1 || len(f.Transfers()) != 1 {
		t.Fatal(f.Offers(), f.Transfers())
	}
}
