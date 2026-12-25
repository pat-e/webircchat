package irc

import (
	"context"
	"log/slog"
	"strings"
	"time"

	"webircchat/internal/db"
)

// dropStep limits how many packs are removed per second and network.
var dropStep = 1000

// left records that the user left a channel. A kick or a lost connection does
// not count, because the user did not choose it.
func (s *Store) left(id, channel string) {
	key, now := strings.ToLower(channel), time.Now()
	s.mu.Lock()
	n, err := s.network(id)
	if err == nil {
		if _, known := n.left[key]; !known {
			n.left[key] = now
		}
	}
	s.mu.Unlock()
	if err == nil {
		err = s.db.MarkLeft(id, key, now)
	}
	if err != nil {
		slog.Warn("Cannot remember that a channel was left", "channel", channel, "error", err)
	}
}

func (s *Store) forgetLeft(id, channel string) {
	key := strings.ToLower(channel)
	s.mu.Lock()
	n := s.networks[id]
	known := false
	if n != nil {
		_, known = n.left[key]
		delete(n.left, key)
	}
	s.mu.Unlock()
	if !known {
		return
	}
	if err := s.db.ClearLeft(id, key); err != nil {
		slog.Warn("Cannot forget a left channel", "channel", channel, "error", err)
	}
}

// findLeft marks channels that the user left before left_channels existed.
func (s *Store) findLeft() error {
	if !s.db.UntrackedLeft {
		return nil
	}
	networks, err := s.db.Networks()
	if err != nil {
		return err
	}
	facets, err := s.db.PackFacets(context.Background())
	if err != nil {
		return err
	}
	for _, n := range networks {
		_, known, wanted := s.session.Get(n.ID)
		if !known {
			continue
		}
		keep := map[string]bool{}
		for _, ch := range append(wanted, n.AutoJoin...) {
			keep[strings.ToLower(ch)] = true
		}
		for _, f := range facets {
			if key := strings.ToLower(f.Channel); f.NetworkID == n.ID && isChannel(key) && !keep[key] {
				keep[key] = true
				s.left(n.ID, key)
			}
		}
	}
	return nil
}

// pruneLeft removes the packs of a channel some time after the user left it.
// Packs of bots that are also in a joined channel move there instead.
func (c *connection) pruneLeft(now time.Time) {
	// Rejoining after a reconnect takes a moment, and so do the user lists.
	if !c.registered || now.Sub(c.connectedAt) < c.leave {
		return
	}
	channel := ""
	s := c.Store
	s.mu.Lock()
	n := s.networks[c.ID]
	joined := map[string]bool{}
	for _, b := range n.Buffers {
		if key := strings.ToLower(b.Target); b.Joined {
			if !n.listed[key] {
				s.mu.Unlock()
				return
			}
			joined[key] = true
		}
	}
	for key, at := range n.left {
		if !joined[key] && now.Sub(at) >= c.leave {
			channel = key
			break
		}
	}
	s.mu.Unlock()
	if channel == "" {
		return
	}
	facets, err := s.db.PackFacets(context.Background())
	budget := dropStep
	for _, f := range facets {
		if f.NetworkID != c.ID || strings.ToLower(f.Channel) != channel {
			continue
		}
		var dropped int
		if dropped, err = s.db.DropPacks(f, c.otherChannel(f), budget); err != nil {
			break
		}
		if budget -= dropped; budget <= 0 {
			return // Continue on the next tick.
		}
	}
	if err != nil {
		slog.Warn("Cannot remove the packs of a left channel", "channel", channel, "error", err)
		s.mu.Lock()
		delete(n.left, channel) // The database keeps it for the next start.
		s.mu.Unlock()
		return
	}
	s.forgetLeft(c.ID, channel)
	s.db.RequestShrink()
}

// otherChannel returns a joined channel that the bot is in.
func (c *connection) otherChannel(f db.PackFacet) string {
	c.Store.mu.Lock()
	defer c.Store.mu.Unlock()
	for _, b := range c.networks[c.ID].Buffers {
		if b.Joined && isChannel(b.Target) && userIndex(b.Users, f.Bot) >= 0 {
			return b.Target
		}
	}
	return ""
}
