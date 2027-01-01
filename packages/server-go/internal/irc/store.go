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
	"webircchat/internal/debuglog"
	"webircchat/internal/models"
	"webircchat/internal/parser"
	"webircchat/internal/yamlstore"
)

const (
	Connected    = "connected"
	Connecting   = "connecting"
	Disconnected = "disconnected"
	Reconnecting = "reconnecting"

	nickServ        = "NickServ"
	overlayLimit    = 200
	unavailableText = "IRC transport is unavailable."
)

var errDisconnected = errors.New("Network disconnected")

// Transport opens connections and writes raw IRC lines without CRLF. It
// reports progress through SetStatus, SetUsers, SetJoined and Log. Its methods
// Connect and Write enqueue work. Disconnect stops and joins the worker.
type Transport interface {
	Connect(models.Network) error
	Disconnect(networkID string)
	Write(networkID, line string) error
}

type network struct {
	models.NetworkState
	searches    map[string]*searchSession
	usersTimers map[string]*time.Timer
	// Channels with a complete user list. Presence is unknown for the others.
	listed    map[string]bool
	left      map[string]time.Time // channels whose packs will be removed
	completed map[string]time.Time
	// Unread messages by lowercase target. The counters of a buffer always
	// match its rows here.
	unread map[string]*unreadRows
	// Requests waiting for a join, by lowercase channel.
	joining map[string]map[chan error]bool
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
	Debug     *debuglog.Logger
	db        *db.DB
	push      models.Push
	alerts    *alerts.Manager
	transport Transport
	batch     *db.MessageBatcher
	// Request queues a pack for the /xdcc command.
	Request func(networkID, channel, bot string, pack int) error
	// CustomFilters returns the active rules of custom-filters.txt. Set it before
	// use. Nil means no rules.
	CustomFilters func() *parser.CustomFilters
	// ChatlogDir receives exported chatlogs. Set it before use.
	ChatlogDir string
	// Pruned messages move to a text archive in ChatlogDir. At ArchiveMaxBytes
	// it is compressed, and ArchiveMaxRotations compressed files are kept. Set
	// both before use.
	ArchiveMaxBytes     int64
	ArchiveMaxRotations int
	// archiveMu serializes changes to archive files. Take no other lock while
	// holding it.
	archiveMu       sync.Mutex
	archiveCache    archiveCache
	archiveCacheTTL time.Duration

	lifecycle       sync.Mutex // serialize start/stop without holding mu across worker shutdown
	closed          bool
	session         *yamlstore.Session
	ui              *yamlstore.Preferences
	mu              sync.Mutex
	networks        map[string]*network
	overlay         []overlay
	unreadSeq       int64
	usersFlushDelay time.Duration
	joinTimeout     time.Duration
}

// New accepts a nil transport, which leaves every network disconnected.
func New(d *db.DB, a *alerts.Manager, push models.Push, transport Transport) *Store {
	s := &Store{db: d, push: push, alerts: a, transport: transport, networks: map[string]*network{},
		archiveCacheTTL: defaultArchiveCacheTTL,
		ArchiveMaxBytes: defaultArchiveBytes, ArchiveMaxRotations: defaultArchiveRotations}
	s.usersFlushDelay, s.joinTimeout = 2*time.Second, defaultJoinTimeout
	d.OnPrune = s.pruned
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
	left, err := s.db.LeftChannels(id)
	if err != nil {
		return nil, err
	}
	n := &network{left: left, searches: map[string]*searchSession{}, usersTimers: map[string]*time.Timer{}, listed: map[string]bool{}, unread: map[string]*unreadRows{}, joining: map[string]map[chan error]bool{}, NetworkState: models.NetworkState{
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
	n.cancelAllUsers()
	clear(n.listed)
	clear(n.searches)
	for channel := range n.joining {
		n.endJoin(channel, errDisconnected)
	}
	for i := range n.Buffers {
		n.Buffers[i].Joined = false
		n.Buffers[i].Users = []models.User{}
	}
}

func (s *Store) publish(id string, b models.BufferState) {
	// Shadow BufferState.Users so counter updates omit the list, while a
	// departed channel explicitly clears the client's previous list.
	var users *[]models.User
	if !b.Joined {
		users = &[]models.User{}
	}
	s.push("channel_update", struct {
		NetworkID string `json:"networkId"`
		models.BufferState
		Users *[]models.User `json:"users,omitempty"`
	}{id, b, users})
}

func (s *Store) State(id string) (models.NetworkState, error) {
	// Read before taking mu, which every message and Search needs.
	saved, savedErr := s.db.Network(id)
	s.mu.Lock()
	defer s.mu.Unlock()
	n, err := s.network(id)
	if err != nil {
		return models.NetworkState{}, err
	}
	if n.Status == Disconnected && savedErr == nil {
		n.Nick = saved.Nick // Show nickname edits before the next connection.
	}
	state := n.NetworkState
	state.Buffers = slices.Clone(state.Buffers)
	for i := range state.Buffers {
		state.Buffers[i].Users = slices.Clone(state.Buffers[i].Users)
	}
	return state, nil
}

func (s *Store) Connect(id string) error {
	// A perform command can itself queue a request on the current network.
	if s.Ready(id, "") {
		return nil
	}
	s.lifecycle.Lock()
	defer s.lifecycle.Unlock()
	if s.closed {
		return errDisconnected
	}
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
	s.lifecycle.Lock()
	defer s.lifecycle.Unlock()
	if _, err := s.State(id); err != nil {
		return err
	}
	if s.transport != nil {
		s.transport.Disconnect(id)
	}
	s.alerts.CancelPending("conn:" + id)
	err := s.SetStatus(id, Disconnected)
	if s.session != nil {
		s.session.Update(id, false, "", false)
	}
	return errors.Join(s.batch.Flush(), err)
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
	if joined {
		n.endJoin(target, nil)
	}
	if s.session != nil && n.Status == Connected {
		s.session.Update(id, true, target, joined)
	}
	if !joined {
		b.Users = []models.User{}
		key := strings.ToLower(b.Target)
		n.cancelUsers(key)
		delete(n.listed, key)
		delete(n.searches, key)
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
	s.publishUsers(n, b)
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

// BotPresent implements the HTTP service's search filter.
func (s *Store) BotPresent(id, bot, target string) bool {
	return s.IsBotPresent(id, bot, target)
}

// IsBotPresent treats incomplete channel lists as unknown. With no channel,
// look for the bot in any joined channel.
func (s *Store) IsBotPresent(id, bot, target string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := s.networks[id]
	if n == nil || n.Status != Connected {
		return true
	}
	if target == "" {
		return slices.ContainsFunc(n.Buffers, func(b models.BufferState) bool { return b.Joined && userIndex(b.Users, bot) >= 0 })
	}
	if !n.listed[strings.ToLower(target)] {
		return true
	}
	b := n.find(target)
	return b == nil || !b.Joined || userIndex(b.Users, bot) >= 0
}

func (s *Store) MarkRead(id, target string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	n, err := s.network(id)
	if err != nil {
		return err
	}
	b := n.buffer(target)
	clearUnread(b)
	delete(n.unread, strings.ToLower(b.Target))
	s.publish(id, *b)
	return nil
}

func (s *Store) customFilters() *parser.CustomFilters {
	if s.CustomFilters == nil {
		return nil
	}
	return s.CustomFilters()
}

// ownNicks lists the names that the user has in saved messages, which custom
// filters never hide.
func (s *Store) ownNicks(id string) []string {
	var nicks []string
	if n, err := s.db.Network(id); err == nil {
		nicks = append(nicks, n.Nick, n.AltNick)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if n := s.networks[id]; n != nil {
		nicks = append(nicks, n.Nick)
	}
	return nicks
}

func isOwn(nicks []string, from string) bool {
	return from != "" && slices.ContainsFunc(nicks, func(nick string) bool { return strings.EqualFold(nick, from) })
}

// Log counts, masks and saves a message, then broadcasts it once committed.
func (s *Store) Log(id, target, kind, from, text string) error {
	m := models.Message{NetworkID: id, Type: kind, FromNick: from, Text: text, Timestamp: time.Now().UnixMilli()}
	var secrets []string
	if strings.EqualFold(target, nickServ) {
		secrets = s.db.NickServSecrets(id)
	}
	m.Target = target
	filtered := s.customFilters().Match(m) && !isOwn(s.ownNicks(id), from)
	hidden := filtered
	if filtered && s.ui != nil {
		prefs, _ := s.ui.Get()
		hidden = prefs.HideCustomFilters
	}
	s.mu.Lock()
	n, err := s.network(id)
	if err != nil {
		s.mu.Unlock()
		return err
	}
	if kind == "notice" && n.completed != nil {
		key := strings.ToLower(target)
		if time.Now().Before(n.completed[key]) && n.find(target) == nil {
			s.mu.Unlock()
			m.Target, m.Silent = target, true
			return s.batch.Add(m)
		}
		delete(n.completed, key)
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
	if channel && incoming {
		m.DetectedPacks = parser.ParsePackAnnouncements(m.Text, from)
		m.IsAnnounce = parser.IsXdccAnnounce(m)
	}
	if channel && (kind == "privmsg" || kind == "notice") {
		n.trackSearch(target, &m, own, time.Now())
	}
	m.IsFiltered = filtered && incoming && !m.IsSearchReply
	m.IsMention = incoming && !m.IsAnnounce && !(m.IsFiltered && hidden) && kind != "notice" &&
		(target != models.Status && !channel || strings.Contains(strings.ToLower(m.Text), strings.ToLower(n.Nick)))
	if m.IsSearchReply {
		m.IsMention = kind != "notice" && parser.AddressesNick(m.Text, n.Nick)
	}
	b := n.buffer(target)
	m.Target = b.Target
	if incoming && (target != models.Status || kind != "notice") {
		s.unreadSeq++
		m.UnreadSeq = s.unreadSeq
		n.addUnread(b, m)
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
	s.mu.Lock()
	debug := s.db.Settings().DebugShowPasswords
	defer s.mu.Unlock()
	type key struct{ network, target string }
	var changed []key
	for _, m := range batch {
		// A transfer can close its PM while the final notices are still batched.
		n := s.networks[m.NetworkID]
		if m.Silent || n != nil && len(n.completed) > 0 && n.find(m.Target) == nil {
			continue
		}
		if n != nil && m.UnreadSeq != 0 {
			n.savedUnread(m)
		}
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
	return s.FilteredHistory(id, target, before, limit, models.HistoryFilter{})
}

func (s *Store) FilteredHistory(id, target string, before int64, limit int, filter models.HistoryFilter) ([]models.Message, error) {
	if err := s.batch.Flush(); err != nil {
		slog.Error("Cannot save messages", "error", err)
	}
	var messages []models.Message
	var err error
	hideAnnounces := filter.HideAnnounces && isChannel(target)
	rules := s.customFilters()
	hideFiltered := filter.HideFiltered && isChannel(target) && rules.Count() > 0
	var own []string
	if hideFiltered {
		own = s.ownNicks(id)
	}
	if !hideAnnounces && !hideFiltered && !filter.HideEvents {
		messages, err = s.db.History(id, target, before, limit)
	} else {
		messages, err = s.db.FilteredHistory(id, target, before, limit, func(m models.Message) bool {
			if m.IsChannelEvent() {
				return !filter.HideEvents
			}
			if hideAnnounces && !m.IsSearchReply && parser.IsXdccAnnounce(m) {
				return false
			}
			return !hideFiltered || !rules.Match(m) || isOwn(own, m.FromNick)
		})
	}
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

// Say sends a private message for the XDCC queue without logging it.
func (s *Store) Say(id, nick, text string) error {
	if !config.Atom(nick) {
		return errors.New("invalid nick")
	}
	return s.write(id, "PRIVMSG "+nick+" :"+text)
}

// CTCP sends a CTCP request, such as a DCC reply.
func (s *Store) CTCP(id, nick, text string) error { return s.Say(id, nick, "\x01"+text+"\x01") }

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
	s.lifecycle.Lock()
	defer s.lifecycle.Unlock()
	// A queued request may have raced the initial disconnect before deletion.
	if s.transport != nil {
		s.transport.Disconnect(id)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.session != nil {
		s.session.Forget(id)
	}
	if n := s.networks[id]; n != nil {
		n.cancelAllUsers()
	}
	delete(s.networks, id)
	s.overlay = slices.DeleteFunc(s.overlay, func(o overlay) bool { return o.network == id })
}

// stop joins all connection workers before flushing the last messages.
func (s *Store) stop() error {
	defer s.archiveCache.clear(s.closed)
	s.mu.Lock()
	ids := []string{}
	for id := range s.networks {
		ids = append(ids, id)
	}
	s.mu.Unlock()
	for _, id := range ids {
		if s.transport != nil {
			s.transport.Disconnect(id)
		}
		s.alerts.CancelPending("conn:" + id)
	}
	err := s.batch.Flush()
	s.mu.Lock()
	for _, n := range s.networks {
		n.cancelAllUsers()
	}
	clear(s.networks)
	s.overlay = nil
	s.mu.Unlock()
	return err
}

func (s *Store) Reset() error {
	s.lifecycle.Lock()
	defer s.lifecycle.Unlock()
	err := s.stop()
	if s.session != nil {
		err = errors.Join(err, s.session.Reset())
	}
	return err
}

// Close preserves desired connections for restart, unlike a manual disconnect.
func (s *Store) Close() error {
	s.lifecycle.Lock()
	defer s.lifecycle.Unlock()
	s.closed = true
	err := s.stop()
	if s.session != nil {
		err = errors.Join(err, s.session.Flush())
	}
	return errors.Join(err, s.batch.Close())
}

func (s *Store) OnTransferStarted(id, bot string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if n := s.networks[id]; n != nil {
		delete(n.completed, strings.ToLower(bot))
	}
}

func (s *Store) OnTransferCompleted(id, bot string) {
	if bot == "" || bot == models.Status || isChannel(bot) || strings.EqualFold(bot, nickServ) {
		return
	}
	key := strings.ToLower(bot)
	if s.ui != nil {
		prefs, _ := s.ui.Get()
		if slices.Contains(prefs.KeepUnread, id+"/"+key) {
			return
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	n := s.networks[id]
	if n == nil {
		return
	}
	if n.completed == nil {
		n.completed = map[string]time.Time{}
	}
	now := time.Now()
	for k, until := range n.completed {
		if !until.After(now) {
			delete(n.completed, k)
		}
	}
	n.completed[key] = now.Add(15 * time.Second)
	delete(n.unread, key)
	old := len(n.Buffers)
	n.Buffers = slices.DeleteFunc(n.Buffers, func(b models.BufferState) bool { return strings.EqualFold(b.Target, bot) })
	if len(n.Buffers) != old {
		s.push("network_state", n.NetworkState)
	}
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
