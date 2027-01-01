package irc

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"time"

	"webircchat/internal/config"
)

const defaultJoinTimeout = 5 * time.Second

// EnsureJoined joins a channel if needed and waits until the server confirms or
// refuses it. It returns the channel in the spelling of its buffer.
func (s *Store) EnsureJoined(ctx context.Context, id, channel string) (string, error) {
	if !isChannel(channel) || !config.Atom(channel) {
		return "", errors.New("invalid channel")
	}
	wait := make(chan error, 1)
	name, err := s.awaitJoin(id, channel, wait)
	if err != nil || name != "" {
		return name, err
	}
	defer s.forgetJoin(id, channel, wait)
	if err := s.write(id, "JOIN "+channel); err != nil {
		return "", err
	}
	timeout := time.NewTimer(s.joinTimeout)
	defer timeout.Stop()
	select {
	case err = <-wait:
	case <-timeout.C:
		err = errors.New("Joining " + channel + " timed out")
	case <-ctx.Done():
		err = ctx.Err()
	}
	if err != nil {
		return "", err
	}
	if name = s.joinedName(id, channel); name == "" {
		return "", errors.New("Not in " + channel)
	}
	return name, nil
}

// awaitJoin returns the name of a channel that is already joined. Otherwise wait
// receives the outcome of the next join.
func (s *Store) awaitJoin(id, channel string, wait chan error) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := s.networks[id]
	if n == nil || n.Status != Connected {
		return "", errDisconnected
	}
	if b := n.find(channel); b != nil && b.Joined {
		return b.Target, nil
	}
	key := strings.ToLower(channel)
	if n.joining[key] == nil {
		n.joining[key] = map[chan error]bool{}
	}
	n.joining[key][wait] = true
	return "", nil
}

func (s *Store) forgetJoin(id, channel string, wait chan error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if n := s.networks[id]; n != nil {
		key := strings.ToLower(channel)
		delete(n.joining[key], wait)
		if len(n.joining[key]) == 0 {
			delete(n.joining, key)
		}
	}
}

func (s *Store) joinedName(id, channel string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if n := s.networks[id]; n != nil && n.Status == Connected {
		if b := n.find(channel); b != nil && b.Joined {
			return b.Target
		}
	}
	return ""
}

// endJoin reports the outcome to everyone waiting for the channel. It runs under
// Store.mu. Each wait channel has room for its only result.
func (n *network) endJoin(channel string, err error) {
	key := strings.ToLower(channel)
	for wait := range n.joining[key] {
		wait <- err
	}
	delete(n.joining, key)
}

func (s *Store) joinFailed(id, channel, message string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if n := s.networks[id]; n != nil {
		n.endJoin(channel, errors.New("Cannot join "+message))
	}
}

// SayInChannel sends text to a joined channel and adds it to the history. Unlike
// Send, it never runs slash commands.
func (s *Store) SayInChannel(id, channel, text string) error {
	if strings.TrimSpace(text) == "" || !config.Line(text) {
		return errors.New("invalid message")
	}
	name := s.joinedName(id, channel)
	if name == "" {
		return errors.New("Not in " + channel)
	}
	state, err := s.State(id)
	if err != nil {
		return err
	}
	if err := s.write(id, "PRIVMSG "+name+" :"+text); err != nil {
		return err
	}
	// The text was sent, so an error here must not invite a second attempt.
	if err := s.logOwn(id, name, "privmsg", state.Nick, text); err != nil {
		slog.Error("Cannot log channel request", "error", err)
	}
	return nil
}
