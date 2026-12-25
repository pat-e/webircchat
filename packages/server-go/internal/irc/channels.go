package irc

import (
	"cmp"
	"log/slog"
	"slices"
	"strings"
	"time"

	"webircchat/internal/models"
)

func userIndex(users []models.User, nick string) int {
	return slices.IndexFunc(users, func(u models.User) bool { return strings.EqualFold(u.Nick, nick) })
}

func (c *connection) support(params []string) {
	for _, token := range params {
		key, value, _ := strings.Cut(token, "=")
		switch key {
		case "PREFIX":
			modes, symbols, ok := strings.Cut(strings.TrimPrefix(value, "("), ")")
			if ok && len(modes) == len(symbols) {
				c.prefixModes, c.symbols = modes, symbols
			}
		case "CHANMODES":
			groups := strings.Split(value, ",")
			if len(groups) == 4 {
				c.alwaysArg, c.setArg = groups[0]+groups[1], groups[2]
			}
		}
	}
}

// Build a fresh Modes slice in PREFIX priority order. Snapshots can safely
// share the old slice even while a MODE update is being processed.
func (c *connection) user(nick, modes string) models.User {
	u := models.User{Nick: nick, Modes: []string{}}
	for i, m := range c.prefixModes {
		if strings.ContainsRune(modes, m) {
			u.Modes = append(u.Modes, string(m))
			if u.Prefix == "" {
				u.Prefix = string(c.symbols[i])
			}
		}
	}
	return u
}

func (c *connection) addNames(ch, line string) {
	key := strings.ToLower(ch)
	for _, name := range strings.Fields(line) {
		modes := ""
		for len(name) > 0 {
			i := strings.IndexByte(c.symbols, name[0])
			if i < 0 {
				break
			}
			modes += string(c.prefixModes[i])
			name = name[1:]
		}
		nick, _, _ := strings.Cut(name, "!")
		if nick != "" {
			c.names[key] = append(c.names[key], c.user(nick, modes))
		}
	}
}

func (c *connection) endNames(ch string) {
	key := strings.ToLower(ch)
	users := c.names[key]
	delete(c.names, key)
	seen := map[string]bool{}
	users = slices.DeleteFunc(users, func(u models.User) bool {
		k := strings.ToLower(u.Nick)
		duplicate := seen[k]
		seen[k] = true
		c.returned(ch, u.Nick)
		return duplicate
	})
	c.SetUsers(c.ID, ch, users)
	bots, err := c.db.ChannelBots(c.ID, ch)
	if err != nil {
		slog.Warn("Cannot check channel bots", "error", err)
	}
	for _, bot := range bots {
		if !seen[strings.ToLower(bot)] {
			c.departed(ch, bot)
		}
	}
}

func (c *connection) topic(ch, nick, text string) {
	s := c.Store
	s.mu.Lock()
	s.networks[c.ID].buffer(ch).Topic = text
	s.mu.Unlock()
	c.log(ch, "topic", nick, text)
}

// All user-list scheduling and publishing runs under Store.mu.
func (n *network) cancelUsers(key string) {
	if timer := n.usersTimers[key]; timer != nil {
		timer.Stop()
		delete(n.usersTimers, key)
	}
}

func (n *network) cancelAllUsers() {
	for key := range n.usersTimers {
		n.cancelUsers(key)
	}
}

func (s *Store) publishUsers(n *network, b *models.BufferState) {
	n.cancelUsers(strings.ToLower(b.Target))
	s.push("users_update", map[string]any{"networkId": n.NetworkID, "target": b.Target, "users": b.Users})
}

// Start one fixed window so continuous changes cannot postpone updates forever.
func (s *Store) scheduleUsers(n *network, b *models.BufferState) {
	if len(b.Users) == 0 {
		s.publishUsers(n, b)
		return
	}
	target := b.Target
	key := strings.ToLower(target)
	if n.usersTimers[key] != nil {
		return
	}
	var timer *time.Timer
	timer = time.AfterFunc(s.usersFlushDelay, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		// Stop cannot recall a callback already waiting for the lock.
		if n.usersTimers[key] != timer {
			return
		}
		// Buffers may have moved as other channels were added.
		if b := n.find(target); b != nil {
			s.publishUsers(n, b)
		} else {
			delete(n.usersTimers, key)
		}
	})
	n.usersTimers[key] = timer
}

func (c *connection) membership(command, nick string, p []string) {
	ch := p[0]
	key := strings.ToLower(ch)
	join := command == "JOIN"
	kind := strings.ToLower(command)
	reason := kind
	if command == "KICK" {
		if len(p) < 2 {
			return
		}
		nick = p[1]
		kind = "part"
		if len(p) > 2 {
			reason = p[2]
		}
	} else if !join && len(p) > 1 {
		reason = p[1]
	}
	own := strings.EqualFold(nick, c.nick)
	if own {
		c.SetJoined(c.ID, ch, join)
		if join {
			c.forgetLeft(c.ID, ch)
			c.alerts.ResolveByKey("chan:"+c.ID+":"+key, "Joined "+ch)
		} else {
			if command == "PART" {
				c.left(c.ID, ch)
			}
			delete(c.names, key)
		}
	} else if join {
		c.returned(ch, nick)
	} else {
		c.departed(ch, nick)
	}
	update := func(users []models.User) []models.User {
		i := userIndex(users, nick)
		if i < 0 && join {
			return append(users, c.user(nick, ""))
		}
		if i >= 0 && !join {
			return slices.Delete(users, i, i+1)
		}
		return users
	}
	if users, ok := c.names[key]; ok {
		c.names[key] = update(users)
	}
	s := c.Store
	s.mu.Lock()
	n := s.networks[c.ID]
	b := n.buffer(ch)
	b.Users = update(b.Users)
	s.scheduleUsers(n, b)
	s.mu.Unlock()
	c.log(ch, kind, nick, reason)
	if c.hooks.Tick != nil {
		c.hooks.Tick()
	}
}

func (c *connection) rename(command, old, value string) {
	quit := command == "QUIT"
	if !quit && value == "" {
		return
	}
	own := strings.EqualFold(old, c.nick)
	if !own {
		c.departed("", old)
		if !quit {
			c.returned("", value)
		}
	}
	update := func(users []models.User, i int) []models.User {
		if quit {
			return slices.Delete(users, i, i+1)
		}
		users[i].Nick = value
		return users
	}
	for key, users := range c.names {
		if i := userIndex(users, old); i >= 0 {
			c.names[key] = update(users, i)
		}
	}
	s := c.Store
	s.mu.Lock()
	n := s.networks[c.ID]
	if own && !quit {
		c.nick = value
		c.identified, c.awaiting, c.submitted = false, false, false
		n.Nick, n.NickSince, n.Identified = value, time.Now().UnixMilli(), false
		s.push("network_state", n.NetworkState)
	}
	var changed []string
	for i := range n.Buffers {
		b := &n.Buffers[i]
		if j := userIndex(b.Users, old); j >= 0 {
			b.Users = update(b.Users, j)
			s.scheduleUsers(n, b)
			changed = append(changed, b.Target)
		}
	}
	s.mu.Unlock()
	kind := strings.ToLower(command)
	for _, ch := range changed {
		c.log(ch, kind, old, cmp.Or(value, kind))
	}
}

func (c *connection) mode(p []string) {
	adding := true
	args := p[2:]
	for _, mode := range p[1] {
		if mode == '+' || mode == '-' {
			adding = mode == '+'
			continue
		}
		if !isChannel(p[0]) {
			if mode == 'r' && strings.EqualFold(p[0], c.nick) {
				c.identify(adding)
			}
			continue
		}
		if len(args) == 0 {
			break
		}
		if !strings.ContainsRune(c.prefixModes, mode) {
			if strings.ContainsRune(c.alwaysArg, mode) || adding && strings.ContainsRune(c.setArg, mode) {
				args = args[1:]
			}
			continue
		}
		nick := args[0]
		args = args[1:]
		update := func(users []models.User) bool {
			i := userIndex(users, nick)
			if i < 0 {
				return false
			}
			modes := strings.ReplaceAll(strings.Join(users[i].Modes, ""), string(mode), "")
			if adding {
				modes += string(mode)
			}
			users[i] = c.user(users[i].Nick, modes)
			return true
		}
		update(c.names[strings.ToLower(p[0])])
		s := c.Store
		s.mu.Lock()
		n := s.networks[c.ID]
		b := n.buffer(p[0])
		if update(b.Users) {
			s.scheduleUsers(n, b)
		}
		s.mu.Unlock()
	}
}

// A socket owns its deadlines. Discarding it cancels every pending prune.
type departure struct{ channel, bot string }

func (c *connection) departed(ch, bot string) {
	c.prune[departure{strings.ToLower(ch), strings.ToLower(bot)}] = time.Now().Add(c.grace)
}

func (c *connection) returned(ch, bot string) {
	key := strings.ToLower(bot)
	delete(c.prune, departure{strings.ToLower(ch), key})
	delete(c.prune, departure{"", key})
}

// pruneDeparted removes at most dropStep packs per tick, so that a bot with a
// long list does not hold up chat. A bot that returns keeps the rest.
func (c *connection) pruneDeparted(now time.Time) {
	budget := dropStep
	for d, until := range c.prune {
		if now.Before(until) {
			continue
		}
		if c.BotPresent(c.ID, d.bot, d.channel) {
			delete(c.prune, d)
			continue
		}
		dropped, err := c.db.PruneBotPacks(c.ID, d.bot, d.channel, budget)
		if err != nil {
			slog.Warn("Cannot prune departed bot packs", "error", err)
		}
		if budget -= dropped; budget <= 0 {
			return // Continue on the next tick.
		}
		delete(c.prune, d)
	}
}
