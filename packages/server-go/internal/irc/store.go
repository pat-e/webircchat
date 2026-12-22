// Package irc keeps the network and buffer state shown by the client and turns
// client commands into IRC lines. A Transport owns the actual connections.
package irc

import (
	"cmp"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"webircchat/internal/alerts"
	"webircchat/internal/config"
	"webircchat/internal/db"
	"webircchat/internal/models"
	"webircchat/internal/parser"
)

const (
	Connected    = "connected"
	Connecting   = "connecting"
	Disconnected = "disconnected"
	Reconnecting = "reconnecting"

	nickServ        = "NickServ"
	overlayLimit    = 200
	unavailableText = "This Go build cannot open IRC connections yet. The IRC engine arrives in Milestone 3."
)

var errDisconnected = errors.New("Network disconnected")

// Transport opens connections and writes raw IRC lines without CRLF. It
// reports progress through SetStatus, SetUsers, SetJoined and Log. Its methods
// must not block on the network and must not call back into the Store.
type Transport interface {
	Connect(models.Network) error
	Disconnect(networkID string)
	Write(networkID, line string) error
}

type network struct {
	models.NetworkState
	// Channels with a complete user list. Presence is unknown for the others.
	listed map[string]bool
}

type overlay struct {
	id           int64
	network      string
	target       string
	text, masked string
}

// Store implements the client's IRC actions. It never calls the queue, alerts
// or batcher while holding mu.
type Store struct {
	db        *db.DB
	push      models.Push
	alerts    *alerts.Manager
	transport Transport
	batch     *db.MessageBatcher
	// Request queues a pack for the /xdcc command.
	Request func(networkID, channel, bot string, pack int) error

	mu       sync.Mutex
	networks map[string]*network
	overlay  []overlay
}

// New accepts a nil transport, which leaves every network disconnected.
func New(d *db.DB, a *alerts.Manager, push models.Push, transport Transport) *Store {
	s := &Store{db: d, push: push, alerts: a, transport: transport, networks: map[string]*network{}}
	s.batch = d.NewMessageBatcher(s.committed)
	return s
}

func isChannel(name string) bool { return strings.HasPrefix(name, "#") || strings.HasPrefix(name, "&") }

func newBuffer(target string) models.BufferState {
	return models.BufferState{Target: target, Users: []models.User{}}
}

// network returns the state of a saved network and creates it on first use.
func (s *Store) network(id string) (*network, error) {
	if n := s.networks[id]; n != nil {
		return n, nil
	}
	saved, err := s.db.Network(id)
	if err != nil {
		return nil, err
	}
	n := &network{listed: map[string]bool{}, NetworkState: models.NetworkState{
		NetworkID: id, Nick: saved.Nick, Status: Disconnected, Buffers: []models.BufferState{newBuffer(models.Status)},
	}}
	s.networks[id] = n
	return n, nil
}

func (n *network) find(target string) *models.BufferState {
	for i := range n.Buffers {
		if strings.EqualFold(n.Buffers[i].Target, target) {
			return &n.Buffers[i]
		}
	}
	return nil
}

func (n *network) buffer(target string) *models.BufferState {
	if b := n.find(target); b != nil {
		return b
	}
	n.Buffers = append(n.Buffers, newBuffer(target))
	return &n.Buffers[len(n.Buffers)-1]
}

func (n *network) leaveAll() {
	n.Identified, n.ConnectedAt, n.NickSince = false, 0, 0
	clear(n.listed)
	for i := range n.Buffers {
		n.Buffers[i].Joined = false
		n.Buffers[i].Users = []models.User{}
	}
}

func (s *Store) publish(id string, b models.BufferState) {
	s.push("channel_update", struct {
		NetworkID string `json:"networkId"`
		models.BufferState
	}{id, b})
}

func (s *Store) State(id string) (models.NetworkState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	n, err := s.network(id)
	if err != nil {
		return models.NetworkState{}, err
	}
	if n.Status == Disconnected {
		// Show nickname edits before the next connection.
		if saved, err := s.db.Network(id); err == nil {
			n.Nick = saved.Nick
		}
	}
	state := n.NetworkState
	state.Buffers = slices.Clone(state.Buffers)
	for i := range state.Buffers {
		state.Buffers[i].Users = slices.Clone(state.Buffers[i].Users)
	}
	return state, nil
}

func (s *Store) Connect(id string) error {
	saved, err := s.db.Network(id)
	if err != nil {
		return err
	}
	if s.transport == nil {
		s.failed(saved, unavailableText)
		return nil
	}
	s.mu.Lock()
	n, err := s.network(id)
	if err != nil || n.Status != Disconnected {
		s.mu.Unlock()
		return err
	}
	n.Status, n.Nick, n.Identified = Connecting, saved.Nick, false
	s.push("network_state", n.NetworkState)
	s.mu.Unlock()
	if err = s.transport.Connect(saved); err != nil {
		if e := s.SetStatus(id, Disconnected); e != nil {
			return e
		}
		s.failed(saved, "Connection failed: "+err.Error())
	}
	return nil
}

func (s *Store) failed(n models.Network, message string) {
	s.alerts.Raise(alerts.Details{Key: "conn:" + n.ID, Category: "connection", NetworkID: n.ID, NetworkName: n.Name,
		Title: "Connection failed", Message: message}, 0)
}

func (s *Store) Disconnect(id string) error {
	s.alerts.CancelPending("conn:" + id)
	if _, err := s.State(id); err != nil {
		return err
	}
	if s.transport != nil {
		s.transport.Disconnect(id)
	}
	return errors.Join(s.batch.Flush(), s.SetStatus(id, Disconnected))
}

// SetStatus records a connection change reported by the transport.
func (s *Store) SetStatus(id, status string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	n, err := s.network(id)
	if err != nil {
		return err
	}
	if status != Connected {
		n.leaveAll()
	} else if n.Status != Connected {
		n.ConnectedAt = time.Now().UnixMilli()
		n.NickSince = n.ConnectedAt
	}
	n.Status = status
	s.push("network_state", n.NetworkState)
	return nil
}

// SetJoined records our own membership in a channel.
func (s *Store) SetJoined(id, target string, joined bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	n, err := s.network(id)
	if err != nil {
		return err
	}
	b := n.buffer(target)
	b.Joined = joined
	if !joined {
		b.Users = []models.User{}
		delete(n.listed, strings.ToLower(target))
	}
	s.publish(id, *b)
	return nil
}

// SetUsers replaces a channel's complete user list.
func (s *Store) SetUsers(id, target string, users []models.User) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	n, err := s.network(id)
	if err != nil {
		return err
	}
	b := n.buffer(target)
	b.Users = append([]models.User{}, users...)
	n.listed[strings.ToLower(target)] = true
	s.push("users_update", map[string]any{"networkId": id, "target": b.Target, "users": b.Users})
	return nil
}

func (s *Store) Ready(id, target string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := s.networks[id]
	if n == nil || n.Status != Connected {
		return false
	}
	if !isChannel(target) {
		return true
	}
	b := n.find(target)
	return b != nil && b.Joined
}

// BotPresent reports false only if a complete user list lacks the bot.
func (s *Store) BotPresent(id, bot, target string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := s.networks[id]
	if n == nil || n.Status != Connected || !n.listed[strings.ToLower(target)] {
		return true
	}
	b := n.find(target)
	return b == nil || !b.Joined || slices.ContainsFunc(b.Users, func(u models.User) bool { return strings.EqualFold(u.Nick, bot) })
}

func (s *Store) MarkRead(id, target string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	n, err := s.network(id)
	if err != nil {
		return err
	}
	b := n.buffer(target)
	b.Unread, b.AnnounceUnread, b.Mentions = 0, 0, 0
	s.publish(id, *b)
	return nil
}

// Log counts, masks and saves a message, then broadcasts it once committed.
func (s *Store) Log(id, target, kind, from, text string) error {
	m := models.Message{NetworkID: id, Type: kind, FromNick: from, Text: text, Timestamp: time.Now().UnixMilli()}
	var secrets []string
	if strings.EqualFold(target, nickServ) {
		secrets = s.db.NickServSecrets(id)
	}
	s.mu.Lock()
	n, err := s.network(id)
	if err != nil {
		s.mu.Unlock()
		return err
	}
	own := strings.EqualFold(from, n.Nick)
	if strings.EqualFold(target, nickServ) {
		if own {
			m.Text = parser.MaskNickServCommand(text)
		} else {
			m.Text = parser.MaskNickServReply(text, secrets)
		}
		if m.Text != text {
			m.RawText = text
		}
	}
	incoming := !own && (kind == "privmsg" || kind == "notice" || kind == "action")
	channel := isChannel(target)
	announce := false
	if channel && incoming {
		m.DetectedPacks = parser.ParsePackAnnouncements(m.Text, from)
		announce = parser.IsXdccAnnounce(m)
	}
	m.IsMention = incoming && !announce && kind != "notice" &&
		(target != models.Status && !channel || strings.Contains(strings.ToLower(m.Text), strings.ToLower(n.Nick)))
	b := n.buffer(target)
	m.Target = b.Target
	if incoming && (target != models.Status || kind != "notice") {
		b.Unread++
	}
	if announce {
		b.AnnounceUnread++
	}
	if m.IsMention {
		b.Mentions++
	}
	s.mu.Unlock()
	return s.batch.Add(m)
}

// logOwn saves a sent message immediately so the next history request has it.
func (s *Store) logOwn(id, target, kind, nick, text string) error {
	return errors.Join(s.Log(id, target, kind, nick, text), s.batch.Flush())
}

// committed broadcasts a saved batch and one counter update per buffer.
func (s *Store) committed(batch []models.Message) {
	debug := s.db.Settings().DebugShowPasswords
	s.mu.Lock()
	defer s.mu.Unlock()
	type key struct{ network, target string }
	var changed []key
	for _, m := range batch {
		if debug && m.RawText != "" {
			s.overlay = append(s.overlay, overlay{m.ID, m.NetworkID, m.Target, m.RawText, m.Text})
			if len(s.overlay) > overlayLimit {
				s.overlay = slices.Delete(s.overlay, 0, len(s.overlay)-overlayLimit)
			}
			m.Text = m.RawText
		}
		s.push("message", m)
		if k := (key{m.NetworkID, m.Target}); !slices.Contains(changed, k) {
			changed = append(changed, k)
		}
	}
	for _, k := range changed {
		if n := s.networks[k.network]; n != nil {
			if b := n.find(k.target); b != nil {
				s.publish(k.network, *b)
			}
		}
	}
}

// History includes messages that are still waiting for a batch.
func (s *Store) History(id, target string, before int64, limit int) ([]models.Message, error) {
	if err := s.batch.Flush(); err != nil {
		slog.Error("Cannot save messages", "error", err)
	}
	messages, err := s.db.History(id, target, before, limit)
	if err != nil || !s.db.Settings().DebugShowPasswords {
		return messages, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range messages {
		for _, o := range s.overlay {
			if o.id == messages[i].ID {
				messages[i].Text = o.text
			}
		}
	}
	return messages, nil
}

// ScrubDebugOverlay masks every password the debug view has revealed.
func (s *Store) ScrubDebugOverlay() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.overlay) == 0 {
		return
	}
	masked := make([]map[string]any, len(s.overlay))
	for i, o := range s.overlay {
		masked[i] = map[string]any{"id": o.id, "networkId": o.network, "target": o.target, "text": o.masked}
	}
	s.overlay = nil
	s.push("messages_masked", masked)
}

func (s *Store) write(id, line string) error {
	if !s.Ready(id, "") {
		return errDisconnected
	}
	return s.transport.Write(id, line)
}

// Join does nothing while disconnected. Autojoin covers the next connection.
func (s *Store) Join(id, target string) error {
	if !config.Atom(target) {
		return errors.New("invalid channel")
	}
	if !s.Ready(id, "") || s.Ready(id, target) && isChannel(target) {
		return nil
	}
	return s.write(id, "JOIN "+target)
}

// Forget drops a network's state after it was disconnected and deleted.
func (s *Store) Forget(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.networks, id)
	s.overlay = slices.DeleteFunc(s.overlay, func(o overlay) bool { return o.network == id })
}

// Reset drops all connections and in-memory state.
func (s *Store) Reset() error {
	s.mu.Lock()
	ids := []string{}
	for id := range s.networks {
		ids = append(ids, id)
	}
	clear(s.networks)
	s.overlay = nil
	s.mu.Unlock()
	if s.transport != nil {
		for _, id := range ids {
			s.transport.Disconnect(id)
		}
	}
	return s.batch.Flush()
}

// Close disconnects and saves pending messages.
func (s *Store) Close() error {
	return errors.Join(s.Reset(), s.batch.Close())
}

// NickServ sends a request and logs it without the credential.
func (s *Store) NickServ(id string, r models.NickServRequest, password string) error {
	state, err := s.State(id)
	if err != nil {
		return err
	}
	if state.Status != Connected {
		return errDisconnected
	}
	var command, masked string
	switch r.Action {
	case "verify":
		command = strings.TrimSpace(r.RawCommand)
		if fields := strings.Fields(command); len(fields) > 1 && strings.EqualFold(fields[0], "/msg") && strings.EqualFold(fields[1], nickServ) {
			command = strings.Join(fields[2:], " ")
		}
		code := strings.TrimSpace(r.Code)
		if command == "" && code == "" {
			return errors.New("Enter a verification code or command")
		}
		command = cmp.Or(command, "VERIFY REGISTER "+state.Nick+" "+code)
		masked = "VERIFY ********"
	case "register", "identify":
		if password == "" {
			return errors.New("Enter a NickServ password or use a saved password")
		}
		verb, suffix := strings.ToUpper(r.Action), ""
		if email := strings.TrimSpace(r.Email); r.Action == "register" && email != "" {
			suffix = " " + email
		}
		command = verb + " " + password + suffix
		masked = verb + " ********" + suffix
	default:
		return errors.New("invalid action")
	}
	if err = s.write(id, "PRIVMSG NickServ :"+command); err != nil {
		return err
	}
	return s.logOwn(id, nickServ, "privmsg", state.Nick, masked)
}
