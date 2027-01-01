package httpapi

import (
	"cmp"
	"context"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"unicode/utf16"

	"webircchat/internal/config"
	"webircchat/internal/models"
	"webircchat/internal/parser"
	"webircchat/internal/queue"
)

// IrcService runs networks and their buffers. Methods return an error for an
// unknown network and broadcast state changes themselves. They must not call
// back into the HTTP server.
type IrcService interface {
	State(networkID string) (models.NetworkState, error)
	Connect(networkID string) error
	Disconnect(networkID string) error
	Ready(networkID, target string) bool
	Join(networkID, channel string) error
	Send(networkID, target, text string) error
	// EnsureJoined joins a channel if needed, waits for the result and returns
	// the channel's actual name.
	EnsureJoined(ctx context.Context, networkID, channel string) (string, error)
	// SayInChannel sends text to a joined channel without running slash commands.
	SayInChannel(networkID, channel, text string) error
	NickServ(networkID string, r models.NickServRequest, password string) error
	MarkRead(networkID, target string) error
	FilteredHistory(networkID, target string, before int64, limit int, filter models.HistoryFilter) ([]models.Message, error)
	// Export writes a buffer's saved history to a text file.
	Export(networkID, target string) (models.ChatlogExport, error)
	// Clear deletes a buffer's history without leaving the channel. A nil
	// export follows the chatlogAutoExportOnClear setting.
	Clear(networkID, target string, export *bool) (models.ClearResult, error)
	ArchiveInfo(networkID, target string) (models.ArchiveInfo, error)
	// ArchiveMessages reads lines backwards from the end of an archive. It
	// validates the tier and index.
	ArchiveMessages(networkID, target, tier string, index, offset, limit int) (models.ArchivePage, error)
	UnloadArchive(networkID, target string) error
	// BotPresent is true unless a complete user list shows the bot left.
	BotPresent(networkID, bot, channel string) bool
	ScrubDebugOverlay()
	// Forget drops the state of a disconnected and deleted network.
	Forget(networkID string)
	Reset() error
}

// QueueService runs XDCC transfers and DCC offers. It broadcasts changes and
// persists downloads-queue.yml itself.
type QueueService interface {
	Transfers() []models.Transfer
	Transfer(id string) (models.Transfer, error)
	CheckDuplicate(queue.DuplicateCheckRequest) queue.DuplicateCheckResult
	Enqueue(queue.Request) (models.Transfer, error)
	// ExpectChannelRequest lets "requested_only" accept the file that a channel
	// command asks for. Cancel it if the command was not sent.
	ExpectChannelRequest(networkID, bot, filename string) (cancel func())
	Import(text string, defaults queue.Request) ([]models.Transfer, error)
	Pause(id string) (models.Transfer, error)
	Resume(id string) (models.Transfer, error)
	Cancel(id string) (models.Transfer, error)
	Retry(id string) (models.Transfer, error)
	Remove(id string) error
	ResumeAll() error
	SetAutoResume(id string, enabled bool) (models.Transfer, error)
	SetAutoResumeAll(enabled bool) error
	Clear() error
	Offers() []models.PendingDccOffer
	Accept(id string) (models.Transfer, error)
	Reject(id string) error
	RemoveNetwork(networkID string) error
	// Tick reconsiders the queue after settings change.
	Tick()
	Reset() error
}

func (s *Server) serviceRoutes() {
	route := func(pattern string, handler func(w http.ResponseWriter, r *http.Request) (any, error)) {
		s.mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			v, err := handler(w, r)
			respond(w, v, err)
		})
	}
	// action routes take only an ID and report success.
	action := func(pattern string, fn func(id string) error) {
		route(pattern, func(w http.ResponseWriter, r *http.Request) (any, error) { return ok, fn(r.PathValue("id")) })
	}

	route("GET /api/alerts", func(http.ResponseWriter, *http.Request) (any, error) { return s.alerts.List() })
	s.mux.HandleFunc("GET /api/alerts/export", s.exportAlerts)
	action("POST /api/alerts/{id}/ack", s.alerts.Ack)
	action("POST /api/alerts/ack-all", func(string) error { return s.alerts.AckAll() })
	route("POST /api/alerts/purge", s.purgeAlerts)

	route("GET /api/extract-passwords", func(http.ResponseWriter, *http.Request) (any, error) { return s.files.ReadExtractPasswords() })
	route("PUT /api/extract-passwords", s.savePasswords)
	route("PATCH /api/extract-passwords", s.savePasswords)
	route("GET /api/custom-filters", func(http.ResponseWriter, *http.Request) (any, error) { return s.files.Filters.Read() })
	route("PUT /api/custom-filters", s.saveFilters)
	route("PATCH /api/custom-filters", s.saveFilters)
	action("POST /api/reset", func(string) error { return s.reset() })

	for verb, fn := range map[string]func(string) error{"connect": s.irc.Connect, "disconnect": s.irc.Disconnect} {
		route("POST /api/networks/{id}/"+verb, func(w http.ResponseWriter, r *http.Request) (any, error) {
			id := r.PathValue("id")
			if err := fn(id); err != nil {
				return nil, err
			}
			return s.irc.State(id)
		})
	}
	route("GET /api/networks/{id}/buffers", func(w http.ResponseWriter, r *http.Request) (any, error) {
		v, err := s.irc.State(r.PathValue("id"))
		return v.Buffers, err
	})
	route("GET /api/networks/{id}/channels", func(w http.ResponseWriter, r *http.Request) (any, error) {
		v, err := s.irc.State(r.PathValue("id"))
		return slices.DeleteFunc(v.Buffers, func(b models.BufferState) bool { return !b.Joined }), err
	})
	route("POST /api/networks/{id}/send", func(w http.ResponseWriter, r *http.Request) (any, error) {
		var p struct {
			Target string `json:"target"`
			Text   string `json:"text"`
		}
		if err := body(w, r, &p, "target", "text"); err != nil {
			return nil, err
		}
		return ok, s.irc.Send(r.PathValue("id"), p.Target, p.Text)
	})
	route("POST /api/networks/{id}/read", func(w http.ResponseWriter, r *http.Request) (any, error) {
		var p struct {
			Target string `json:"target"`
		}
		if err := body(w, r, &p, "target"); err != nil {
			return nil, err
		}
		if !config.Atom(p.Target) {
			return nil, invalid("target")
		}
		return ok, s.irc.MarkRead(r.PathValue("id"), p.Target)
	})
	route("POST /api/networks/{id}/export", func(w http.ResponseWriter, r *http.Request) (any, error) {
		var p struct {
			Target string `json:"target"`
		}
		if err := body(w, r, &p, "target"); err != nil {
			return nil, err
		}
		if !config.Atom(p.Target) {
			return nil, invalid("target")
		}
		return s.irc.Export(r.PathValue("id"), p.Target)
	})
	route("POST /api/networks/{id}/clear", func(w http.ResponseWriter, r *http.Request) (any, error) {
		var p struct {
			Target string `json:"target"`
			Export *bool  `json:"export"`
		}
		if err := body(w, r, &p, "target"); err != nil {
			return nil, err
		}
		if !config.Atom(p.Target) {
			return nil, invalid("target")
		}
		return s.irc.Clear(r.PathValue("id"), p.Target, p.Export)
	})
	route("GET /api/networks/{id}/archive/info", func(w http.ResponseWriter, r *http.Request) (any, error) {
		target := r.URL.Query().Get("target")
		if !config.Atom(target) {
			return nil, invalid("target")
		}
		return s.irc.ArchiveInfo(r.PathValue("id"), target)
	})
	route("GET /api/networks/{id}/archive/messages", s.archiveMessages)
	route("POST /api/networks/{id}/archive/unload", func(w http.ResponseWriter, r *http.Request) (any, error) {
		var p struct {
			Target string `json:"target"`
		}
		if err := body(w, r, &p, "target"); err != nil {
			return nil, err
		}
		if !config.Atom(p.Target) {
			return nil, invalid("target")
		}
		return ok, s.irc.UnloadArchive(r.PathValue("id"), p.Target)
	})
	route("POST /api/networks/{id}/nickserv", s.nickServ)

	q := s.queue
	route("GET /api/xdcc/transfers", func(http.ResponseWriter, *http.Request) (any, error) { return q.Transfers(), nil })
	route("POST /api/xdcc/check-duplicate", s.checkDuplicate)
	route("POST /api/xdcc/transfers", s.enqueue)
	route("POST /api/xdcc/channel-request", s.channelRequest)
	for pattern, fn := range map[string]func(string) (models.Transfer, error){
		"GET /api/xdcc/transfers/{id}":         q.Transfer,
		"POST /api/xdcc/transfers/{id}/pause":  q.Pause,
		"POST /api/xdcc/transfers/{id}/resume": q.Resume,
		"POST /api/xdcc/transfers/{id}/cancel": q.Cancel,
		"POST /api/xdcc/transfers/{id}/retry":  q.Retry,
		"POST /api/xdcc/offers/{id}/accept":    q.Accept,
	} {
		route(pattern, func(w http.ResponseWriter, r *http.Request) (any, error) { return fn(r.PathValue("id")) })
	}
	action("DELETE /api/xdcc/transfers/{id}", q.Remove)
	action("POST /api/xdcc/offers/{id}/reject", q.Reject)
	action("POST /api/xdcc/transfers/resume-all", func(string) error { return q.ResumeAll() })
	action("POST /api/xdcc/transfers/clear", func(string) error { return q.Clear() })
	route("PATCH /api/xdcc/transfers/{id}", func(w http.ResponseWriter, r *http.Request) (any, error) {
		var p struct {
			AutoResume bool `json:"autoResume"`
		}
		if err := body(w, r, &p, "autoResume"); err != nil {
			return nil, err
		}
		return q.SetAutoResume(r.PathValue("id"), p.AutoResume)
	})
	route("POST /api/xdcc/transfers/auto-resume", func(w http.ResponseWriter, r *http.Request) (any, error) {
		var p struct {
			Enabled bool `json:"enabled"`
		}
		if err := body(w, r, &p, "enabled"); err != nil {
			return nil, err
		}
		return ok, q.SetAutoResumeAll(p.Enabled)
	})
	route("GET /api/xdcc/offers", func(http.ResponseWriter, *http.Request) (any, error) { return q.Offers(), nil })
	route("POST /api/xdcc/parse", func(w http.ResponseWriter, r *http.Request) (any, error) {
		p, err := readPaste(w, r)
		if err != nil {
			return nil, err
		}
		return parser.ParseSmartPaste(p.Text, p.Bot), nil
	})
	route("POST /api/xdcc/import", s.importPaste)
}

func invalid(field string) error { return fmt.Errorf("invalid %s", field) }

// body decodes known fields into dst with exact names and rejects nulls.
func body(w http.ResponseWriter, r *http.Request, dst any, required ...string) error {
	p, err := readObject(w, r)
	if err != nil {
		return err
	}
	for _, key := range required {
		if _, ok := p[key]; !ok {
			return fmt.Errorf("missing %s", key)
		}
	}
	return p.Apply(dst, false)
}

func (s *Server) archiveMessages(w http.ResponseWriter, r *http.Request) (any, error) {
	q := r.URL.Query()
	target := q.Get("target")
	if !config.Atom(target) {
		return nil, invalid("target")
	}
	index, offset, limit := 1, 0, 100
	for name, dst := range map[string]*int{"index": &index, "offset": &offset, "limit": &limit} {
		if q.Has(name) {
			n, err := strconv.Atoi(q.Get(name))
			if err != nil {
				return nil, invalid(name)
			}
			*dst = n
		}
	}
	if offset < 0 {
		return nil, invalid("offset")
	}
	if limit < 1 || limit > 500 {
		return nil, invalid("limit")
	}
	return s.irc.ArchiveMessages(r.PathValue("id"), target, q.Get("tier"), index, offset, limit)
}

func (s *Server) exportAlerts(w http.ResponseWriter, r *http.Request) {
	text, err := s.alerts.ExportText()
	if err != nil {
		respond(w, nil, err)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="webircchat-alerts.txt"`)
	w.Write([]byte(text))
}

func (s *Server) purgeAlerts(w http.ResponseWriter, r *http.Request) (any, error) {
	p, err := readObject(w, r)
	if err != nil {
		return nil, err
	}
	var days *int
	if raw := string(p["olderThanDays"]); raw == "" || raw == "null" {
		delete(p, "olderThanDays")
	} else {
		days = new(int)
	}
	v := struct {
		OlderThanDays int  `json:"olderThanDays"`
		IncludeActive bool `json:"includeActive"`
	}{}
	if err = p.Apply(&v, false); err != nil {
		return nil, err
	}
	if days != nil {
		if *days = v.OlderThanDays; *days < 1 {
			return nil, invalid("olderThanDays")
		}
	}
	return ok, s.alerts.Purge(days, v.IncludeActive)
}

// readContent decodes the text of a file from the settings editor.
func readContent(w http.ResponseWriter, r *http.Request) (string, error) {
	var p struct {
		Content string `json:"content"`
	}
	if err := body(w, r, &p, "content"); err != nil {
		return "", err
	}
	if len(p.Content) > 1_000_000 && len(utf16.Encode([]rune(p.Content))) > 1_000_000 {
		return "", invalid("content")
	}
	return p.Content, nil
}

func (s *Server) savePasswords(w http.ResponseWriter, r *http.Request) (any, error) {
	content, err := readContent(w, r)
	if err != nil {
		return nil, err
	}
	s.change.Lock()
	defer s.change.Unlock()
	return s.files.SaveExtractPasswords(content)
}

// saveFilters also broadcasts the new rules, through Filters.OnChange.
func (s *Server) saveFilters(w http.ResponseWriter, r *http.Request) (any, error) {
	content, err := readContent(w, r)
	if err != nil {
		return nil, err
	}
	s.change.Lock()
	defer s.change.Unlock()
	return s.files.Filters.Save(content)
}

// reset restores a fresh installation. It keeps downloads, presets.yml,
// request-rules.yml, extract-passwords.txt and custom-filters.txt.
func (s *Server) reset() error {
	s.change.Lock()
	defer s.change.Unlock()
	for _, step := range []func() error{
		s.files.ResetManualPresets,
		s.queue.Reset,
		s.irc.Reset,
		s.files.RemoveSession,
		func() error { return s.alerts.Purge(nil, true) },
		s.db.Reset,
		func() error {
			if s.debug != nil {
				return s.debug.SetEnabled(false, "factory reset")
			}
			return nil
		},
		s.files.UI.Reset,
	} {
		if err := step(); err != nil {
			return err
		}
	}
	s.pushState()
	return nil
}

func (s *Server) nickServ(w http.ResponseWriter, r *http.Request) (any, error) {
	p := struct {
		Action             string `json:"action"`
		Password           string `json:"password"`
		UseDefaultPassword bool   `json:"useDefaultPassword"`
		Email              string `json:"email"`
		Code               string `json:"code"`
		RawCommand         string `json:"rawCommand"`
		SavePerform        bool   `json:"savePerform"`
		SaveAsDefault      bool   `json:"saveAsDefault"`
	}{SavePerform: true}
	if err := body(w, r, &p, "action"); err != nil {
		return nil, err
	}
	for _, v := range []string{p.Password, p.Email, p.Code, p.RawCommand} {
		if !config.Line(v) {
			return nil, invalid("line")
		}
	}
	id := r.PathValue("id")
	email, explicit := strings.TrimSpace(p.Email), strings.TrimSpace(p.Password)
	password := explicit
	if password == "" && p.UseDefaultPassword {
		password = s.db.Settings().DefaultNickServPassword
	}
	s.change.Lock()
	defer s.change.Unlock()
	err := s.irc.NickServ(id, models.NickServRequest{Action: p.Action, Email: email, Code: p.Code, RawCommand: p.RawCommand}, password)
	if err != nil {
		return nil, err
	}
	if p.Action != "verify" && p.SavePerform {
		if err = s.db.SaveNickServLogin(id, password); err != nil {
			return nil, err
		}
	}
	if p.SaveAsDefault && (email != "" || explicit != "") {
		defaults := map[string]string{}
		if email != "" {
			defaults["defaultNickServEmail"] = email
		}
		if explicit != "" {
			defaults["defaultNickServPassword"] = explicit
		}
		patch, err := config.Fields(defaults)
		if err != nil {
			return nil, err
		}
		v, err := s.db.UpdateSettings(patch)
		if err != nil {
			return nil, err
		}
		s.hub.Push("settings_update", v.Public())
	}
	return ok, nil
}

func (s *Server) checkDuplicate(w http.ResponseWriter, r *http.Request) (any, error) {
	var p struct {
		queue.DuplicateCheckRequest
		Items []queue.DuplicateCheckRequest `json:"items"`
	}
	if err := body(w, r, &p); err != nil {
		return nil, err
	}
	single := p.Items == nil
	if single {
		p.Items = []queue.DuplicateCheckRequest{p.DuplicateCheckRequest}
	}
	results := make([]queue.DuplicateCheckResult, len(p.Items))
	for i, item := range p.Items {
		if !config.Atom(item.Bot) || item.PackNumber < 1 || !config.Line(item.Filename) {
			return nil, invalid("pack")
		}
		if err := r.Context().Err(); err != nil {
			return nil, err
		}
		results[i] = s.queue.CheckDuplicate(item)
	}
	if single {
		return results[0], nil
	}
	return results, nil
}

func (s *Server) enqueue(w http.ResponseWriter, r *http.Request) (any, error) {
	var p struct {
		NetworkID  string `json:"networkId"`
		Channel    string `json:"channel"`
		Bot        string `json:"bot"`
		PackNumber int    `json:"packNumber"`
		Filename   string `json:"filename"`
	}
	if err := body(w, r, &p, "networkId", "bot", "packNumber"); err != nil {
		return nil, err
	}
	return s.queue.Enqueue(queue.Request{NetworkID: p.NetworkID, Channel: p.Channel, Bot: p.Bot, PackNumber: p.PackNumber, Filename: p.Filename})
}

// channelRequest posts a command such as "!get <file>" in the channel where a bot
// takes requests, and joins that channel first if needed.
func (s *Server) channelRequest(w http.ResponseWriter, r *http.Request) (any, error) {
	var p struct {
		NetworkID      string `json:"networkId"`
		Host           string `json:"host"`
		RequestChannel string `json:"requestChannel"`
		Command        string `json:"command"`
		Bot            string `json:"bot"`
		PackNumber     int    `json:"packNumber"`
		Filename       string `json:"filename"`
	}
	if err := body(w, r, &p, "requestChannel", "command"); err != nil {
		return nil, err
	}
	command := strings.TrimSpace(p.Command)
	switch {
	case len(p.RequestChannel) < 2 || !strings.ContainsAny(p.RequestChannel[:1], "#&") || !config.Atom(p.RequestChannel):
		return nil, invalid("requestChannel")
	case command == "" || !config.Line(p.Command):
		return nil, invalid("command")
	case p.Bot != "" && !config.Atom(p.Bot):
		return nil, invalid("bot")
	case p.PackNumber < 0:
		return nil, invalid("packNumber")
	case !config.Line(p.Filename):
		return nil, invalid("filename")
	}
	networks, err := s.networks()
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(networks, func(n models.PublicNetwork) bool { return p.NetworkID != "" && n.ID == p.NetworkID })
	if i < 0 {
		i = slices.IndexFunc(networks, func(n models.PublicNetwork) bool { return p.Host != "" && strings.EqualFold(n.Host, p.Host) })
	}
	if i < 0 {
		return nil, statusError{404, "Unknown network"}
	}
	n := networks[i]
	if !s.irc.Ready(n.ID, "") {
		return nil, statusError{409, fmt.Sprintf("Connect to %s first", cmp.Or(n.Name, n.Host))}
	}
	channel, err := s.irc.EnsureJoined(r.Context(), n.ID, p.RequestChannel)
	if err != nil {
		return nil, statusError{409, err.Error()}
	}
	// The bot can answer at once, so expect its offer before asking.
	cancel := s.queue.ExpectChannelRequest(n.ID, p.Bot, p.Filename)
	if err = s.irc.SayInChannel(n.ID, channel, command); err != nil {
		cancel()
		return nil, statusError{409, err.Error()}
	}
	return map[string]any{"ok": true, "networkId": n.ID, "channel": channel, "command": command}, nil
}

type paste struct {
	Text      string `json:"text"`
	NetworkID string `json:"networkId"`
	Channel   string `json:"channel"`
	Bot       string `json:"bot"`
	Filename  string `json:"filename"`
}

func readPaste(w http.ResponseWriter, r *http.Request) (paste, error) {
	var p paste
	if err := body(w, r, &p, "text"); err != nil {
		return p, err
	}
	for name, v := range map[string]string{"channel": p.Channel, "bot": p.Bot} {
		if v != "" && !config.Atom(v) {
			return p, invalid(name)
		}
	}
	if !config.Line(p.Filename) {
		return p, invalid("filename")
	}
	return p, nil
}

func (s *Server) importPaste(w http.ResponseWriter, r *http.Request) (any, error) {
	p, err := readPaste(w, r)
	if err != nil {
		return nil, err
	}
	s.change.Lock()
	defer s.change.Unlock()
	items, err := s.queue.Import(p.Text, queue.Request{NetworkID: p.NetworkID, Channel: p.Channel, Bot: p.Bot, Filename: p.Filename})
	// A failed import can still have saved networks.
	s.pushState()
	return items, err
}
