package irc

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

type joinResult struct {
	name string
	err  error
}

func (m *server) ensureJoined(ctx context.Context, channel string) <-chan joinResult {
	done := make(chan joinResult, 1)
	go func() {
		name, err := m.EnsureJoined(ctx, m.id, channel)
		done <- joinResult{name, err}
	}()
	return done
}

func (m *server) result(done <-chan joinResult) joinResult {
	m.Helper()
	select {
	case r := <-done:
		return r
	case <-time.After(4 * time.Second):
		m.Fatal("EnsureJoined did not return")
		return joinResult{}
	}
}

func (m *server) waiting() int {
	m.Store.mu.Lock()
	defer m.Store.mu.Unlock()
	return len(m.networks[m.id].joining)
}

func TestEnsureJoined(t *testing.T) {
	m := mock(t, map[string]any{"nick": "me"}, Hooks{})
	if _, err := m.EnsureJoined(t.Context(), m.id, "#a"); !errors.Is(err, errDisconnected) {
		t.Fatal(err)
	}
	m.connect()
	m.expect("NICK me", userLine)
	m.sync(welcome)
	m.joinTimeout = 3 * time.Second

	// Other channels do not end the wait, and the spelling can differ.
	done := m.ensureJoined(t.Context(), "#Lounge")
	m.expect("JOIN #Lounge")
	m.sync(":me!u@h JOIN #other", ":bob!u@h JOIN #lounge", ":irc.test 403 me #gone :No such channel")
	select {
	case r := <-done:
		t.Fatal(r)
	default:
	}
	m.send(":me!u@h JOIN #lounge")
	if r := m.result(done); r.err != nil || r.name != "#lounge" {
		t.Fatal(r)
	}
	if name, err := m.EnsureJoined(t.Context(), m.id, "#LOUNGE"); err != nil || name != "#lounge" {
		t.Fatal(name, err)
	}
	m.sync() // No second JOIN.

	for _, c := range []struct{ line, want string }{
		{":irc.test 473 me #x :Cannot join channel (+i)", "Cannot join #x: Cannot join channel (+i)"},
		{":irc.test 403 me #X :No such channel", "Cannot join #X: No such channel"},
		{":irc.test 477 me #x :Identify first", "Cannot join #x: Identify first"},
		{":irc.test 470 me #x ##x :Forwarding to another channel", "Cannot join #x: ##x: Forwarding to another channel"},
	} {
		done = m.ensureJoined(t.Context(), "#x")
		m.expect("JOIN #x")
		m.send(c.line)
		if r := m.result(done); r.name != "" || r.err == nil || r.err.Error() != c.want {
			t.Fatal(c.line, r)
		}
	}

	ctx, cancel := context.WithCancel(t.Context())
	done = m.ensureJoined(ctx, "#x")
	m.expect("JOIN #x")
	cancel()
	if r := m.result(done); !errors.Is(r.err, context.Canceled) {
		t.Fatal(r)
	}

	m.joinTimeout = 20 * time.Millisecond
	done = m.ensureJoined(t.Context(), "#x")
	m.expect("JOIN #x")
	if r := m.result(done); r.err == nil || !strings.Contains(r.err.Error(), "timed out") {
		t.Fatal(r)
	}
	if n := m.waiting(); n != 0 {
		t.Fatal(n, "waits left behind")
	}
	if err := m.SayInChannel(m.id, "#x", "!get a"); err == nil {
		t.Fatal("sent to a channel that is not joined")
	}

	m.joinTimeout = 3 * time.Second
	done = m.ensureJoined(t.Context(), "#x")
	m.expect("JOIN #x")
	m.conn.Close()
	if r := m.result(done); !errors.Is(r.err, errDisconnected) {
		t.Fatal(r)
	}
}
