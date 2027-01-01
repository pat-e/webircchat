package httpapi

import (
	"cmp"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"

	"webircchat/internal/alerts"
	"webircchat/internal/config"
	"webircchat/internal/db"
	"webircchat/internal/debuglog"
	"webircchat/internal/models"
	"webircchat/internal/yamlstore"
)

// Options holds the server's dependencies. The services broadcast through
// Hub.Push, so create the hub first.
type Options struct {
	Debug  *debuglog.Logger
	Config config.Config
	DB     *db.DB
	Files  *yamlstore.Store
	Hub    *Hub
	Alerts *alerts.Manager
	IRC    IrcService
	Queue  QueueService
}

type Server struct {
	debug  *debuglog.Logger
	cfg    config.Config
	db     *db.DB
	files  *yamlstore.Store
	hub    *Hub
	alerts *alerts.Manager
	irc    IrcService
	queue  QueueService
	mux    *http.ServeMux
	// change orders configuration updates and full snapshots.
	change sync.Mutex
}

func New(o Options) *Server {
	s := &Server{debug: o.Debug, cfg: o.Config, db: o.DB, files: o.Files, hub: o.Hub, alerts: o.Alerts, irc: o.IRC, queue: o.Queue, mux: http.NewServeMux()}
	m := s.mux
	s.files.Filters.OnChange(func(f models.CustomFilters) { s.hub.Push("custom_filters_update", f) })
	s.files.UI.OnChange(func(v models.UiPrefs) { s.hub.Push("ui_prefs_update", v) })
	s.serviceRoutes()
	m.HandleFunc("GET /ws", s.websocket)
	m.HandleFunc("GET /api", notFound)
	m.HandleFunc("GET /api/", notFound)
	m.HandleFunc("GET /api/config", s.configuration)
	m.HandleFunc("GET /api/state", func(w http.ResponseWriter, r *http.Request) { v, err := s.state(); respond(w, v, err) })
	m.HandleFunc("GET /api/presets", func(w http.ResponseWriter, r *http.Request) { send(w, 200, s.files.Presets()) })
	m.HandleFunc("GET /api/request-rules", func(w http.ResponseWriter, r *http.Request) { send(w, 200, s.files.Rules()) })
	m.HandleFunc("GET /api/settings", func(w http.ResponseWriter, r *http.Request) { send(w, 200, s.db.Settings().Public()) })
	m.HandleFunc("GET /api/ui-prefs", func(w http.ResponseWriter, r *http.Request) { v, _ := s.files.UI.Get(); send(w, 200, v) })
	m.HandleFunc("GET /api/networks", func(w http.ResponseWriter, r *http.Request) { v, err := s.networks(); respond(w, v, err) })
	m.HandleFunc("GET /api/networks/{id}", func(w http.ResponseWriter, r *http.Request) {
		n, err := s.db.Network(r.PathValue("id"))
		respond(w, n.PublicNetwork, err)
	})
	m.HandleFunc("POST /api/networks", s.saveNetwork)
	m.HandleFunc("DELETE /api/networks/{id}", s.deleteNetwork)
	for _, method := range []string{"PUT ", "PATCH "} {
		m.HandleFunc(method+"/api/networks/{id}", s.saveNetwork)
		m.HandleFunc(method+"/api/settings", s.settings)
		m.HandleFunc(method+"/api/ui-prefs", s.preferences)
	}
	m.HandleFunc("GET /api/search", s.search)
	m.HandleFunc("GET /api/xdcc/search", s.search)
	m.HandleFunc("GET /api/history", s.history)
	m.HandleFunc("GET /api/networks/{id}/messages", s.history)
	m.HandleFunc("GET /", static(os.DirFS(filepath.Join(s.files.Root, "packages", "client", "dist"))))
	return s
}

var ok = map[string]bool{"ok": true}

func send(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(data)
}

// statusError is an error with an HTTP status other than 400.
type statusError struct {
	status  int
	message string
}

func (e statusError) Error() string { return e.message }

func respond(w http.ResponseWriter, data any, err error) {
	if err != nil {
		status := 400
		var e statusError
		if errors.As(err, &e) {
			status = e.status
		}
		send(w, status, map[string]string{"error": err.Error()})
		return
	}
	send(w, 200, data)
}

func notFound(w http.ResponseWriter, r *http.Request) {
	send(w, 404, map[string]string{"error": "Not found"})
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path, base := r.URL.Path, s.cfg.BasePath
	if path == "/healthz" || path == base+"/healthz" {
		if r.Method == http.MethodGet || r.Method == http.MethodHead {
			send(w, 200, ok)
		} else {
			notFound(w, r)
		}
		return
	}
	// Only explicitly public routes bypass authentication. Authenticate API
	// handlers after ServeMux routing so URL normalization cannot skip the check.
	if path == base && base != "" && r.Method == "GET" {
		http.Redirect(w, r, base+"/", 302)
		return
	}
	if !strings.HasPrefix(path, base+"/") {
		notFound(w, r)
		return
	}
	if base != "" {
		r = r.Clone(r.Context())
		r.URL.Path = strings.TrimPrefix(path, base)
		r.URL.RawPath = ""
	}
	_, pattern := s.mux.Handler(r)
	public := pattern == "GET /"
	if !public && s.cfg.Password != "" && !s.authorized(r) {
		w.Header().Set("WWW-Authenticate", `Basic realm="WebIRC"`)
		send(w, 401, map[string]any{"error": "Unauthorized", "usernameRequired": s.cfg.Username != ""})
		return
	}
	s.mux.ServeHTTP(w, r)
}

func (s *Server) authorized(r *http.Request) bool {
	expected := s.cfg.Password
	if s.cfg.Username != "" {
		expected = s.cfg.Username + ":" + expected
	}
	auth := r.Header.Get("Authorization")
	var value string
	if strings.HasPrefix(auth, "Bearer ") {
		value = auth[7:]
	}
	if strings.HasPrefix(auth, "Basic ") {
		pair, err := base64.StdEncoding.DecodeString(auth[6:])
		if err == nil {
			if s.cfg.Username != "" {
				value = string(pair)
			} else {
				_, value, _ = strings.Cut(string(pair), ":")
			}
		}
	}
	if r.URL.Path == "/ws" && value == "" {
		value = r.URL.Query().Get("token")
	}
	a, b := sha256.Sum256([]byte(value)), sha256.Sum256([]byte(expected))
	return subtle.ConstantTimeCompare(a[:], b[:]) == 1
}

func static(root fs.FS) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(r.URL.Path, "/")
		if name == "" {
			name = "index.html"
		}
		info, err := fs.Stat(root, name)
		if err != nil || info.IsDir() {
			if strings.Contains(name, ".") {
				notFound(w, r)
				return
			}
			name = "index.html"
		}
		f, err := root.Open(name)
		if err != nil {
			notFound(w, r)
			return
		}
		defer f.Close()
		info, err = f.Stat()
		reader, ok := f.(io.ReadSeeker)
		if err != nil || !ok || !info.Mode().IsRegular() {
			notFound(w, r)
			return
		}
		http.ServeContent(w, r, name, info.ModTime(), reader)
	}
}

func (s *Server) configuration(w http.ResponseWriter, r *http.Request) {
	c := s.cfg
	auth := c.ExternalAuth
	if auth == "" {
		switch {
		case r.Header.Get("X-Authentik-Username") != "":
			auth = "Authentik"
		case r.Header.Get("Cf-Access-Authenticated-User-Email") != "":
			auth = "Cloudflare Access"
		case r.Header.Get("Remote-User") != "":
			auth = "Reverse proxy"
		}
	}
	send(w, 200, map[string]any{
		"basePath": c.BasePath, "downloadDir": c.DownloadDir,
		"incompleteDir": c.IncompleteDir, "chatlogDir": c.ChatlogDir, "debugLogDir": c.DebugLogDir, "debugLogFile": s.debug.Path(), "configDir": c.ConfigDir, "defaultCtcpVersion": models.DefaultCTCPVersion,
		"historyLimit": c.History, "authEnabled": c.Password != "",
		"authUsernameEnabled": c.Password != "" && c.Username != "", "externalAuth": auth,
	})
}

func (s *Server) networks() ([]models.PublicNetwork, error) {
	rows, err := s.db.Networks()
	result := make([]models.PublicNetwork, len(rows))
	for i, n := range rows {
		result[i] = n.PublicNetwork
	}
	return result, err
}

func (s *Server) state() (models.State, error) {
	var v models.State
	var err error
	if v.Networks, err = s.networks(); err != nil {
		return v, err
	}
	if v.Alerts, err = s.alerts.List(); err != nil {
		return v, err
	}
	v.States = make([]models.NetworkState, len(v.Networks))
	for i, n := range v.Networks {
		if v.States[i], err = s.irc.State(n.ID); err != nil {
			return v, err
		}
	}
	v.Transfers = s.queue.Transfers()
	v.Offers = s.queue.Offers()
	v.Settings = s.db.Settings().Public()
	v.RequestRules = s.files.Rules().Rules
	v.UiPrefs, v.UiPrefsInitialized = s.files.UI.Get()
	// Reading the file applies edits made by hand. Without it, the old rules stay.
	if _, err := s.files.Filters.Read(); err != nil {
		slog.Warn("Cannot read custom filters", "error", err)
	}
	v.CustomFilters = s.files.Filters.Active()
	return v, nil
}

func readObject(w http.ResponseWriter, r *http.Request) (config.Patch, error) {
	var p config.Patch
	b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil || json.Unmarshal(b, &p) != nil || p == nil {
		return nil, errors.New("expected a JSON object")
	}
	return p, nil
}

func readPatch(w http.ResponseWriter, r *http.Request) config.Patch {
	p, err := readObject(w, r)
	if err != nil {
		respond(w, nil, err)
	}
	return p
}

// DebugLimit serializes the asynchronous limit notification with settings saves.
func (s *Server) DebugLimit() {
	s.change.Lock()
	defer s.change.Unlock()
	if s.debug.Enabled() {
		return
	}
	v, err := s.db.UpdateSettings(config.Patch{"debugLogEnabled": json.RawMessage("false")})
	if err != nil {
		slog.Error("Cannot disable debug trace", "error", err)
	} else {
		s.hub.Push("settings_update", v.Public())
	}
	s.alerts.Raise(alerts.Details{Key: "debug:limit", Category: "debug", Title: "Debug log limit reached",
		Message: fmt.Sprintf("%s reached 5 MB and was turned off automatically. Turning it on again starts a new file.", s.debug.Path())}, 0)
}

func (s *Server) settings(w http.ResponseWriter, r *http.Request) {
	p := readPatch(w, r)
	if p == nil {
		return
	}
	s.change.Lock()
	wasOn := s.db.Settings().DebugLogEnabled
	v, err := s.db.UpdateSettings(p)
	if err == nil && s.debug != nil && wasOn != v.DebugLogEnabled {
		if err = s.debug.SetEnabled(v.DebugLogEnabled, ""); err != nil && v.DebugLogEnabled {
			var rollback error
			v, rollback = s.db.UpdateSettings(config.Patch{"debugLogEnabled": json.RawMessage("false")})
			err = errors.Join(err, rollback)
		} else if v.DebugLogEnabled && s.alerts != nil {
			err = s.alerts.ResolveByKey("debug:limit", "Debug log re-enabled")
		}
	}
	if err == nil {
		if !v.DebugShowPasswords {
			s.irc.ScrubDebugOverlay()
		}
		s.hub.Push("settings_update", v.Public())
		s.queue.Tick()
	}
	s.change.Unlock()
	respond(w, v.Public(), err)
}

func (s *Server) preferences(w http.ResponseWriter, r *http.Request) {
	p := readPatch(w, r)
	if p == nil {
		return
	}
	s.change.Lock()
	v, err := s.files.UI.Update(p)
	s.change.Unlock()
	respond(w, v, err)
}

func (s *Server) saveNetwork(w http.ResponseWriter, r *http.Request) {
	p := readPatch(w, r)
	if p == nil {
		return
	}
	s.change.Lock()
	defer s.change.Unlock()
	id := r.PathValue("id")
	n, err := s.db.SaveNetwork(id, p)
	if err == nil && id == "" && n.AutoConnect {
		err = s.irc.Connect(n.ID)
	}
	if err == nil {
		s.pushState()
	}
	respond(w, n.PublicNetwork, err)
}

func (s *Server) deleteNetwork(w http.ResponseWriter, r *http.Request) {
	s.change.Lock()
	defer s.change.Unlock()
	id := r.PathValue("id")
	err := s.irc.Disconnect(id)
	if err == nil {
		err = s.alerts.ResolveMatching(func(a alerts.Details) bool { return a.NetworkID == id }, "Network removed")
	}
	if err == nil {
		err = s.queue.RemoveNetwork(id)
	}
	if err == nil {
		err = s.db.DeleteNetwork(id)
	}
	if err == nil {
		s.irc.Forget(id)
		s.pushState()
	}
	respond(w, ok, err)
}

func (s *Server) history(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	id := r.PathValue("id")
	if id == "" {
		id = q.Get("networkId")
	}
	target := q.Get("target")
	before, limit := int64(9007199254740991), 100
	var err error
	if q.Has("before") {
		before, err = strconv.ParseInt(q.Get("before"), 10, 64)
	}
	if q.Has("limit") && err == nil {
		limit, err = strconv.Atoi(q.Get("limit"))
	}
	if err != nil || id == "" || !config.Atom(target) || limit < 1 || limit > 500 {
		respond(w, nil, errors.New("invalid history query"))
		return
	}
	enabled := func(key string) bool {
		value := q.Get(key)
		return value == "1" || value == "true"
	}
	items, err := s.irc.FilteredHistory(id, target, before, limit, models.HistoryFilter{
		HideAnnounces: enabled("hideAnnounces"),
		HideEvents:    enabled("hideEvents"),
		HideFiltered:  enabled("hideFiltered"),
	})
	respond(w, items, err)
}

func (s *Server) search(w http.ResponseWriter, r *http.Request) {
	params := r.URL.Query()
	channel, network := params.Get("channel"), params.Get("networkId")
	// The browser cancels a search when the user starts another one.
	ctx := r.Context()
	facets, err := s.db.PackFacets(ctx)
	if err != nil {
		respond(w, nil, err)
		return
	}
	// Bots spell a channel in several ways. Show each network's first spelling.
	// Channels of the same name on other networks stay separate.
	names := map[db.ChannelRef]string{}
	key := func(network, channel string) db.ChannelRef {
		return db.ChannelRef{NetworkID: network, Channel: strings.ToLower(channel)}
	}
	selected := func(f db.PackFacet) bool {
		return channel == "" || f.Channel == channel && (network == "" || f.NetworkID == network)
	}
	// Any other order means newest first.
	opts := db.SearchOptions{Query: params.Get("q"), Channel: channel, Bot: params.Get("bot"), Oldest: params.Get("order") == "oldest"}
	total := 0
	present := make([]bool, len(facets))
	for i, f := range facets {
		total += f.Packs
		if present[i] = s.irc.BotPresent(f.NetworkID, f.Bot, f.Channel); !present[i] {
			opts.Hidden = append(opts.Hidden, f)
		}
		k := key(f.NetworkID, f.Channel)
		if names[k] == "" {
			names[k] = f.Channel
		}
		facets[i].Channel = names[k]
		if ref := (db.ChannelRef{NetworkID: f.NetworkID, Channel: f.Channel}); channel != "" && selected(facets[i]) && !slices.Contains(opts.Channels, ref) {
			opts.Channels = append(opts.Channels, ref)
		}
	}
	if channel != "" && network != "" && len(opts.Channels) == 0 {
		opts.Channels = []db.ChannelRef{{NetworkID: network, Channel: channel}}
	}
	items, err := s.db.SearchFiltered(ctx, opts)
	if err != nil {
		respond(w, nil, err)
		return
	}
	for i, p := range items {
		items[i].Channel = cmp.Or(names[key(p.NetworkID, p.Channel)], p.Channel)
	}
	channels, bots := []string{}, []string{}
	networkChannels := []db.ChannelRef{}
	for i, f := range facets {
		if !present[i] {
			continue
		}
		if f.Channel != "" && (opts.Bot == "" || strings.EqualFold(f.Bot, opts.Bot)) {
			channels = append(channels, f.Channel)
			if ref := (db.ChannelRef{NetworkID: f.NetworkID, Channel: f.Channel}); !slices.Contains(networkChannels, ref) {
				networkChannels = append(networkChannels, ref)
			}
		}
		if f.Bot != "" && selected(f) {
			bots = append(bots, f.Bot)
		}
	}
	respond(w, map[string]any{"results": items, "channels": sortedNames(channels), "networkChannels": networkChannels, "bots": sortedNames(bots), "warnings": []string{}, "totalIndexed": total}, nil)
}

// sortedNames orders names ignoring case and drops exact duplicates.
func sortedNames(names []string) []string {
	slices.SortFunc(names, func(a, b string) int {
		return cmp.Or(strings.Compare(strings.ToLower(a), strings.ToLower(b)), strings.Compare(a, b))
	})
	return slices.Compact(names)
}
