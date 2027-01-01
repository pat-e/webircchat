package httpapi

import (
	"bufio"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"webircchat/internal/alerts"
	"webircchat/internal/config"
	"webircchat/internal/db"
	"webircchat/internal/dcc"
	"webircchat/internal/debuglog"
	"webircchat/internal/irc"
	"webircchat/internal/models"
	"webircchat/internal/queue"
	"webircchat/internal/yamlstore"
)

type fixture struct {
	t         *testing.T
	server    *httptest.Server
	db        *db.DB
	files     *yamlstore.Store
	alerts    *alerts.Manager
	irc       *irc.Store
	queue     *queue.Queue
	wire      *wire
	downloads string
}

// wire is a transport that records what would be sent.
type wire struct {
	mu    sync.Mutex
	lines []string
}

func (w *wire) Connect(models.Network) error { return nil }
func (w *wire) Disconnect(string)            {}
func (w *wire) Write(_, line string) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.lines = append(w.lines, line)
	return nil
}

func (w *wire) take() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	lines := w.lines
	w.lines = nil
	return lines
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func setup(t *testing.T, base, user, password string, seed ...func(*db.DB)) fixture {
	t.Helper()
	c, err := config.Load()
	must(t, err)
	c.ConfigDir, c.ChatlogDir = t.TempDir(), filepath.Join(t.TempDir(), "chatlogs")
	c.BasePath, c.Username, c.Password = base, user, password
	d, err := db.Open(c)
	must(t, err)
	for _, initDB := range seed {
		initDB(d)
	}
	root := t.TempDir()
	dist := filepath.Join(root, "packages/client/dist")
	must(t, os.MkdirAll(dist, 0755))
	for _, name := range []string{"index.html", "bundle.js"} {
		must(t, os.WriteFile(filepath.Join(dist, name), []byte(name), 0644))
	}
	for _, name := range []string{"presets.yml", "presets_manual.yml", "request-rules.yml"} {
		data, err := os.ReadFile(filepath.Join("../../../..", name))
		must(t, err)
		must(t, os.WriteFile(filepath.Join(root, name), data, 0600))
	}
	files, err := yamlstore.Open(c.ConfigDir, root)
	must(t, err)
	hub := NewHub()
	a := alerts.New(d, hub.Push)
	line := &wire{}
	chat := irc.New(d, a, hub.Push, line)
	chat.ChatlogDir = c.ChatlogDir
	chat.CustomFilters = files.Filters.Rules
	downloads := t.TempDir()
	q, err := queue.New(d, files, chat, a, hub.Push, dcc.New(downloads, t.TempDir()))
	must(t, err)
	chat.Request = q.Request
	c.DebugLogDir = t.TempDir()
	var api *Server
	dbg := debuglog.New(c.DebugLogDir, 512, func() { api.DebugLimit() })
	t.Cleanup(func() { must(t, dbg.Close()) })
	api = New(Options{Config: c, DB: d, Files: files, Hub: hub, Alerts: a, IRC: chat, Queue: q, Debug: dbg})
	server := httptest.NewServer(api)
	t.Cleanup(func() {
		api.Close()
		server.Close()
		q.Close()
		must(t, chat.Close())
		a.Close()
		d.Close()
	})
	return fixture{t, server, d, files, a, chat, q, line, downloads}
}

func (f fixture) request(method, path, body, auth string, status int) string {
	f.t.Helper()
	r, err := http.NewRequest(method, f.server.URL+path, strings.NewReader(body))
	must(f.t, err)
	if auth != "" {
		r.Header.Set("Authorization", auth)
	}
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	res, err := f.server.Client().Do(r)
	must(f.t, err)
	defer res.Body.Close()
	data, err := io.ReadAll(res.Body)
	must(f.t, err)
	if res.StatusCode != status {
		f.t.Fatalf("%s %s: %d want %d: %s", method, path, res.StatusCode, status, data)
	}
	if status == 401 && res.Header.Get("WWW-Authenticate") != `Basic realm="WebIRC"` {
		f.t.Fatal("challenge missing")
	}
	return string(data)
}

func basic(s string) string { return "Basic " + base64.StdEncoding.EncodeToString([]byte(s)) }

func TestAuthAndSPA(t *testing.T) {
	f := setup(t, "/chat", "user", "p:ass")
	for _, path := range []string{"/healthz", "/chat/healthz"} {
		if !strings.Contains(f.request("GET", path, "", "", 200), `"ok":true`) {
			t.Fatal(path)
		}
	}
	for _, path := range []string{"/chat", "/chat/", "/chat/deep/link"} {
		if f.request("GET", path, "", "", 200) != "index.html" {
			t.Fatal(path)
		}
	}
	if f.request("GET", "/chat/bundle.js", "", "", 200) != "bundle.js" {
		t.Fatal("missing asset")
	}
	f.request("GET", "/chat/missing.js", "", "", 404)
	f.request("GET", "/api/state", "", "", 404)
	for _, path := range []string{"/chat/api", "/chat/api/state?token=user:p:ass", "/chat/ws", "/chat/api/unknown"} {
		if !strings.Contains(f.request("GET", path, "", "", 401), `"usernameRequired":true`) {
			t.Fatal(path)
		}
	}
	f.request("GET", "/chat/api/unknown", "", "Bearer user:p:ass", 404)
	f.request("GET", "/chat/api/state", "", basic("wrong:p:ass"), 401)
	f.request("GET", "/chat/api/state", "", basic("user:p:ass"), 200)
	f.request("GET", "/chat/api/state", "", "Bearer user:p:ass", 200)
	f.request("POST", "/chat/api/networks", "{}", "", 401)
}

func TestPasswordOnly(t *testing.T) {
	f := setup(t, "", "", "p:ass")
	if !strings.Contains(f.request("GET", "/api/config", "", "", 401), `"usernameRequired":false`) {
		t.Fatal("wrong challenge")
	}
	f.request("GET", "/api/state", "", basic("any:p:ass"), 200)
	f.request("GET", "/api/state", "", "Bearer p:ass", 200)
	f.request("GET", "/api/state", "", "Bearer any:p:ass", 401)
}

func TestFilteredHistory(t *testing.T) {
	f := setup(t, "", "", "")
	var n models.PublicNetwork
	must(t, json.Unmarshal([]byte(f.request("POST", "/api/networks", `{"host":"good"}`, "", 200)), &n))
	const target = "#ELITEWAREZ"
	for _, text := range []string{"first", "second"} {
		must(t, f.irc.Log(n.ID, target, "privmsg", "alice", text))
	}
	for range 250 {
		must(t, f.irc.Log(n.ID, target, "privmsg", "Bot", "** Bandwidth Usage **"))
	}
	for _, event := range []string{"join", "part", "quit", "nick"} {
		must(t, f.irc.Log(n.ID, target, event, "bob", event))
	}

	get := func(url string) []models.Message {
		t.Helper()
		var rows []models.Message
		must(t, json.Unmarshal([]byte(f.request("GET", url, "", "", 200)), &rows))
		return rows
	}
	path := "/api/networks/" + n.ID + "/messages?target=%23ELITEWAREZ"
	rows := get(path + "&limit=50&hideAnnounces=1&hideEvents=1")
	if len(rows) != 2 || rows[0].Text != "first" || rows[1].Text != "second" {
		t.Fatalf("filtered page: %+v", rows)
	}
	alias := "/api/history?networkId=" + n.ID + "&target=%23ELITEWAREZ"
	if got := get(alias + "&hideAnnounces=true&hideEvents=true"); len(got) != 2 || got[0].ID != rows[0].ID || got[1].ID != rows[1].ID {
		t.Fatalf("alias page: %+v", got)
	}
	// Up to 50 announcements over the limit of 200 wait for the next pruning.
	all := len(get(path + "&limit=500"))
	if all < 202 || all > 252 {
		t.Errorf("got %d rows", all)
	}
	for query, want := range map[string]int{"&hideAnnounces=1": 6, "&hideEvents=true": all - 4} {
		if got := len(get(path + "&limit=500" + query)); got != want {
			t.Errorf("%s: got %d rows, want %d", query, got, want)
		}
	}
}

func TestNetworkHistoryAndSearch(t *testing.T) {
	f := setup(t, "", "", "")
	for _, body := range []string{`{}`, `{"host":"bad host"}`, `{"host":"good","nick":"bad\nnick"}`, `{"host":"good","port":0}`} {
		f.request("POST", "/api/networks", body, "", 400)
	}
	data := f.request("POST", "/api/networks", `{"host":"good","tls":true,"saslPassword":"hidden","password":"server-secret","performCommands":["hidden"]}`, "", 200)
	var n models.PublicNetwork
	must(t, json.Unmarshal([]byte(data), &n))
	if n.ID == "" || n.Port != 6697 {
		t.Fatal(data)
	}
	path := "/api/networks/" + n.ID
	for _, s := range []string{data, f.request("GET", "/api/networks", "", "", 200), f.request("GET", path, "", "", 200), f.request("PUT", path, `{"name":"new"}`, "", 200), f.request("GET", "/api/state", "", "", 200)} {
		if strings.Contains(s, "server-secret") || strings.Contains(s, `"password"`) || strings.Contains(s, "saslPassword") || strings.Contains(s, "performCommands") {
			t.Fatal(s)
		}
	}
	saved, err := f.db.Network(n.ID)
	must(t, err)
	if saved.Password != "server-secret" || saved.Name != "new" {
		t.Fatal(saved)
	}
	_, err = f.db.Message(models.Message{NetworkID: n.ID, Target: "#test", Text: "Announcement", DetectedPacks: []models.Pack{{Bot: "Bot", PackNumber: 1, Filename: "file.zip"}}})
	must(t, err)
	for _, url := range []string{path + "/messages?target=%23test", "/api/history?networkId=" + n.ID + "&target=%23TEST"} {
		if !strings.Contains(f.request("GET", url, "", "", 200), "Announcement") {
			t.Fatal(url)
		}
		f.request("GET", url+"&limit=501", "", "", 400)
	}
	for _, url := range []string{"/api/search", "/api/xdcc/search"} {
		got := f.request("GET", url+"?q=file+bot", "", "", 200)
		if !strings.Contains(got, "file.zip") || !strings.Contains(got, `"totalIndexed":1`) {
			t.Fatal(got)
		}
	}
	f.request("DELETE", path, "", "", 200)
	if strings.TrimSpace(f.request("GET", "/api/networks", "", "", 200)) != "[]" {
		t.Fatal("delete failed")
	}
}

func TestYAMLReload(t *testing.T) {
	f := setup(t, "/irc", "", "")
	for _, name := range []string{"presets", "request-rules"} {
		v := f.request("GET", "/irc/api/"+name, "", "", 200)
		if strings.Contains(v, "warning") || !strings.Contains(v, "configPath") {
			t.Fatal(v)
		}
	}
	must(t, os.WriteFile(filepath.Join(f.files.Dir, "request-rules.yml"), []byte("rules: []"), 0600))
	if !strings.Contains(f.request("GET", "/irc/api/state", "", "", 200), `"requestRules":[]`) {
		t.Fatal("stale rules")
	}
	must(t, os.WriteFile(filepath.Join(f.files.Dir, "presets_manual.yml"), []byte("includeDefaults: false"), 0600))
	if !strings.Contains(f.request("GET", "/irc/api/presets", "", "", 200), `"presets":[]`) {
		t.Fatal("stale presets")
	}
}

func TestWebSocketAndUpdates(t *testing.T) {
	f := setup(t, "/chat", "admin", "pass")
	const auth = "Bearer admin:pass"
	url := "ws" + strings.TrimPrefix(f.server.URL, "http") + "/chat/ws"
	_, resp, err := websocket.DefaultDialer.Dial(url+"?token=wrong", nil)
	if err == nil || resp == nil || resp.StatusCode != 401 {
		t.Fatal(resp, err)
	}
	resp.Body.Close()
	dialer := websocket.Dialer{EnableCompression: true}
	ws, resp, err := dialer.Dial(url+"?token=admin%3Apass", nil)
	must(t, err)
	defer ws.Close()
	if ext := resp.Header.Get("Sec-WebSocket-Extensions"); !strings.Contains(ext, "permessage-deflate") {
		t.Fatalf("compression not negotiated: %q", ext)
	}
	read := func(kind string) string {
		t.Helper()
		must(t, ws.SetReadDeadline(time.Now().Add(5*time.Second)))
		var event struct {
			Type string          `json:"type"`
			Data json.RawMessage `json:"data"`
		}
		must(t, ws.ReadJSON(&event))
		if event.Type != kind || strings.Contains(string(event.Data), "secret") {
			t.Fatalf("%s %s", event.Type, event.Data)
		}
		return string(event.Data)
	}
	initial := read("init_state")
	if initial != strings.TrimSpace(f.request("GET", "/chat/api/state", "", auth, 200)) {
		t.Fatal(initial)
	}
	for _, key := range []string{"alerts", "networks", "states", "offers", "transfers"} {
		if !strings.Contains(initial, `"`+key+`":[]`) {
			t.Fatal(initial)
		}
	}
	f.request("PATCH", "/chat/api/settings", `{"maxPerBot":0}`, auth, 400)
	v := f.request("PATCH", "/chat/api/settings", `{"defaultNickServPassword":"secret"}`, auth, 200)
	if strings.Contains(v, "secret") || !strings.Contains(v, `"hasDefaultNickServPassword":true`) || read("settings_update") != strings.TrimSpace(v) {
		t.Fatal(v)
	}
	if v != f.request("GET", "/chat/api/settings", "", auth, 200) {
		t.Fatal("settings changed")
	}
	for method, want := range map[string]string{"PATCH": `"autoCloseBotChats":false`, "PUT": `"autoCloseBotChats":true`} {
		v = f.request(method, "/chat/api/settings", "{"+want+"}", auth, 200)
		if !strings.Contains(v, want) || read("settings_update") != strings.TrimSpace(v) {
			t.Fatal(v)
		}
	}
	// Changes made by the server itself are broadcast too.
	if _, err = f.files.UI.Hide("n", "Bot"); err != nil || !strings.Contains(read("ui_prefs_update"), `"hidden":["n/bot"]`) {
		t.Fatal(err)
	}
	f.request("PATCH", "/chat/api/ui-prefs", `{"bogus":true}`, auth, 400)
	v = f.request("PATCH", "/chat/api/ui-prefs", `{"monospace":true}`, auth, 200)
	if read("ui_prefs_update") != strings.TrimSpace(v) || v != f.request("GET", "/chat/api/ui-prefs", "", auth, 200) {
		t.Fatal(v)
	}
	if !strings.Contains(v, `"autoScroll":true`) {
		t.Fatal(v)
	}
	v = f.request("PATCH", "/chat/api/ui-prefs", `{"autoScroll":false}`, auth, 200)
	if !strings.Contains(v, `"autoScroll":false`) || read("ui_prefs_update") != strings.TrimSpace(v) || v != f.request("GET", "/chat/api/ui-prefs", "", auth, 200) {
		t.Fatal(v)
	}
	f.request("POST", "/chat/api/networks", `{"host":"irc.test","password":"secret"}`, auth, 200)
	state := read("init_state")
	if !strings.Contains(state, `"target":"*status"`) || !strings.Contains(state, `"uiPrefsInitialized":true`) || strings.Contains(state, `"defaultNickServPassword"`) {
		t.Fatal(state)
	}
}

func TestWebSocketShutdown(t *testing.T) {
	f := setup(t, "", "", "")
	hub := NewHub()
	api := New(Options{Config: config.Config{}, DB: f.db, Files: f.files, Hub: hub, Alerts: f.alerts, IRC: f.irc, Queue: f.queue})
	server := httptest.NewServer(api)
	defer server.Close()
	dial := func() *websocket.Conn {
		t.Helper()
		ws, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http")+"/ws", nil)
		must(t, err)
		t.Cleanup(func() { ws.Close() })
		must(t, ws.SetReadDeadline(time.Now().Add(5*time.Second)))
		_, data, err := ws.ReadMessage()
		must(t, err)
		if !strings.Contains(string(data), `"init_state"`) {
			t.Fatalf("%s", data)
		}
		return ws
	}
	// finish reads until the connection ends and returns the last message.
	finish := func(ws *websocket.Conn) (string, error) {
		last := ""
		for {
			_, data, err := ws.ReadMessage()
			if err != nil {
				return last, err
			}
			last = string(data)
		}
	}
	type result struct {
		last string
		err  error
	}
	results := make(chan result, 3)
	for range cap(results) {
		ws := dial()
		go func() { last, err := finish(ws); results <- result{last, err} }()
	}
	silent := dial() // does not answer the close frame until later

	// Broadcast during the shutdown to expose races and second writers.
	stop, stopped := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(stopped)
		for {
			select {
			case <-stop:
				return
			default:
				hub.Push("offer_removed", "x")
				time.Sleep(100 * time.Microsecond)
			}
		}
	}()
	time.Sleep(5 * time.Millisecond)
	start := time.Now()
	api.Close()
	if took := time.Since(start); took > time.Second {
		t.Fatalf("shutdown took %s", took)
	}
	close(stop)
	<-stopped
	api.Close() // main closes twice

	check := func(last string, err error) {
		t.Helper()
		if last != `{"type":"server_shutdown","data":{"reason":"Server shutting down"}}` {
			t.Errorf("last message %q", last)
		}
		if !websocket.IsCloseError(err, websocket.CloseGoingAway) {
			t.Errorf("close error %v", err)
		}
	}
	for range cap(results) {
		r := <-results
		check(r.last, r.err)
	}
	check(finish(silent))
}

func TestSearchLivePresence(t *testing.T) {
	f := setup(t, "", "", "")
	must(t, f.irc.Start(f.files, irc.Hooks{}))
	listener, err := net.ListenTCP("tcp", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	must(t, err)
	defer listener.Close()
	network := f.request("POST", "/api/networks", fmt.Sprintf(`{"host":"127.0.0.1","port":%d,"nick":"me","autoConnect":true}`, listener.Addr().(*net.TCPAddr).Port), "", 200)
	var n models.PublicNetwork
	must(t, json.Unmarshal([]byte(network), &n))
	must(t, listener.SetDeadline(time.Now().Add(4*time.Second)))
	conn, err := listener.Accept()
	must(t, err)
	defer conn.Close()
	must(t, conn.SetDeadline(time.Now().Add(4*time.Second)))
	scanner := bufio.NewScanner(conn)
	send := func(lines string) {
		t.Helper()
		_, err := io.WriteString(conn, lines+"\r\nPING :sync\r\n")
		must(t, err)
		for scanner.Scan() {
			if scanner.Text() == "PONG :sync" {
				return
			}
		}
		t.Fatal("no PONG", scanner.Err())
	}
	send(":irc.test 001 me :OK\r\n:me!u@h JOIN #ch\r\n:irc.test 353 me = #ch :me Bot\r\n:irc.test 366 me #ch :end\r\n:Bot!u@h PRIVMSG #ch :#8 2x [1G] archive.zip")
	if !strings.Contains(f.request("GET", "/api/networks/"+n.ID+"/messages?target=%23ch", "", "", 200), "archive.zip") {
		t.Fatal("missing history")
	}
	search := func() string { return f.request("GET", "/api/xdcc/search?q=archive", "", "", 200) }
	if got := search(); !strings.Contains(got, "archive.zip") {
		t.Fatal(got)
	}
	send(":Bot!u@h PART #ch")
	if got := search(); strings.Contains(got, "archive.zip") || !strings.Contains(got, `"totalIndexed":1`) {
		t.Fatal(got)
	}
	send(":Bot!u@h JOIN #ch")
	if got := search(); !strings.Contains(got, "archive.zip") {
		t.Fatal(got)
	}
	f.request("POST", "/api/reset", "", "", 200)
	if _, err = os.Stat(filepath.Join(f.files.Dir, "session.yml")); !os.IsNotExist(err) {
		t.Fatal(err)
	}
}

func TestSearchFacets(t *testing.T) {
	f := setup(t, "", "", "")
	must(t, f.irc.Start(f.files, irc.Hooks{}))
	listener, err := net.ListenTCP("tcp", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	must(t, err)
	defer listener.Close()
	network := f.request("POST", "/api/networks", fmt.Sprintf(`{"host":"127.0.0.1","port":%d,"nick":"me","autoConnect":true}`, listener.Addr().(*net.TCPAddr).Port), "", 200)
	var n models.PublicNetwork
	must(t, json.Unmarshal([]byte(network), &n))
	must(t, listener.SetDeadline(time.Now().Add(4*time.Second)))
	conn, err := listener.Accept()
	must(t, err)
	defer conn.Close()
	must(t, conn.SetDeadline(time.Now().Add(4*time.Second)))
	lines := []string{":irc.test 001 me :OK"}
	for channel, users := range map[string]string{
		"#THE.SOURCE": "Source", "#zombie-warez": "ZombieOne ZombieTwo", "#HorribleSubs": "Idle", "#offline": "Other",
	} {
		lines = append(lines, ":me!u@h JOIN "+channel, ":irc.test 353 me = "+channel+" :me "+users, ":irc.test 366 me "+channel+" :end")
	}
	_, err = io.WriteString(conn, strings.Join(lines, "\r\n")+"\r\nPING :sync\r\n")
	must(t, err)
	scanner := bufio.NewScanner(conn)
	synced := false
	for !synced && scanner.Scan() {
		synced = scanner.Text() == "PONG :sync"
	}
	if !synced {
		t.Fatal("no PONG", scanner.Err())
	}

	var batch []models.Message
	add := func(channel, bot, name string, number int) {
		batch = append(batch, models.Message{NetworkID: n.ID, Target: channel, Timestamp: int64(number),
			DetectedPacks: []models.Pack{{Bot: bot, PackNumber: number, Filename: name}}})
	}
	add("#zombie-warez", "ZombieOne", "old.one.zip", 1)
	add("#zombie-warez", "ZombieOne", "old.two.zip", 2)
	add("#zombie-warez", "ZombieTwo", "old.three.zip", 3)
	add("#zombie-warez", "Gone", "gone.zip", 4)
	add("#offline", "Absent", "absent.zip", 5)
	for i := range 501 {
		add("#THE.SOURCE", "Source", fmt.Sprintf("new.%d.zip", i), 100+i)
	}
	add("#Zombie-Warez", "ZombieTwo", "old.four.zip", 6) // Another spelling.
	other, err := f.db.SaveNetwork("", config.Patch{"host": []byte(`"other.test"`)})
	must(t, err)
	batch = append(batch, models.Message{NetworkID: other.ID, Target: "#ZOMBIE-WAREZ", DetectedPacks: []models.Pack{{Bot: "Elsewhere", PackNumber: 1, Filename: "elsewhere.zip"}}})
	// The same spelling on a third network.
	third, err := f.db.SaveNetwork("", config.Patch{"host": []byte(`"third.test"`)})
	must(t, err)
	batch = append(batch, models.Message{NetworkID: third.ID, Target: "#ZOMBIE-WAREZ", DetectedPacks: []models.Pack{{Bot: "Third", PackNumber: 1, Filename: "third.zip"}}})
	_, err = f.db.SaveMessagesBatch(batch)
	must(t, err)

	type response struct {
		Results  []models.SearchResult
		Channels []string
		Bots     []string

		NetworkChannels []db.ChannelRef
	}
	search := func(query string) response {
		t.Helper()
		var r response
		must(t, json.Unmarshal([]byte(f.request("GET", "/api/xdcc/search?"+query, "", "", 200)), &r))
		return r
	}
	zombie := db.ChannelRef{NetworkID: n.ID, Channel: "#Zombie-Warez"}
	elsewhere := []db.ChannelRef{{NetworkID: other.ID, Channel: "#ZOMBIE-WAREZ"}, {NetworkID: third.ID, Channel: "#ZOMBIE-WAREZ"}}
	for _, c := range []struct {
		query, channel string
		count          int
		bots           []string
	}{
		{"q=", "#THE.SOURCE", 500, []string{"Elsewhere", "Source", "Third", "ZombieOne", "ZombieTwo"}},
		{"q=&channel=%23ZOMBIE-WAREZ", "#ZOMBIE-WAREZ", 2, []string{"Elsewhere", "Third"}},
		{"q=&channel=%23ZOMBIE-WAREZ&networkId=" + other.ID, "#ZOMBIE-WAREZ", 1, []string{"Elsewhere"}},
		{"q=&channel=%23ZOMBIE-WAREZ&networkId=" + third.ID, "#ZOMBIE-WAREZ", 1, []string{"Third"}},
		{"q=&channel=%23THE.SOURCE&networkId=" + third.ID, "", 0, nil},
		{"q=&channel=%23Zombie-Warez&networkId=" + n.ID, "#Zombie-Warez", 4, []string{"ZombieOne", "ZombieTwo"}},
		{"q=&channel=%23Zombie-Warez", "#Zombie-Warez", 4, []string{"ZombieOne", "ZombieTwo"}},
		{"q=&bot=zombieone", "#Zombie-Warez", 2, []string{"Elsewhere", "Source", "Third", "ZombieOne", "ZombieTwo"}},
		{"q=three&channel=%23Zombie-Warez&bot=ZombieTwo", "#Zombie-Warez", 1, []string{"ZombieOne", "ZombieTwo"}},
		{"q=three&channel=%23Zombie-Warez&bot=ZombieOne", "#Zombie-Warez", 0, []string{"ZombieOne", "ZombieTwo"}},
	} {
		got := search(c.query)
		all := []string{"#THE.SOURCE", "#ZOMBIE-WAREZ", "#Zombie-Warez"}
		refs := append([]db.ChannelRef{{NetworkID: n.ID, Channel: "#THE.SOURCE"}, zombie}, elsewhere...)
		if strings.Contains(c.query, "&bot=") {
			// A bot narrows the channels to its own.
			all, refs = []string{zombie.Channel}, []db.ChannelRef{zombie}
		}
		if len(got.Results) != c.count || !slices.Equal(got.Channels, all) || !slices.Equal(got.Bots, c.bots) {
			t.Fatalf("%s: %d results, channels %q, bots %q", c.query, len(got.Results), got.Channels, got.Bots)
		}
		if len(got.NetworkChannels) != len(refs) {
			t.Fatalf("%s: network channels %v", c.query, got.NetworkChannels)
		}
		for _, ref := range refs {
			if !slices.Contains(got.NetworkChannels, ref) {
				t.Fatalf("%s: %v lacks %v", c.query, got.NetworkChannels, ref)
			}
		}
		for _, r := range got.Results {
			if r.Channel != c.channel {
				t.Fatalf("%s: unexpected channel %q", c.query, r.Channel)
			}
		}
	}
	// The order applies to all packs, not only to the newest 500.
	for query, want := range map[string][]int{
		"q=": {600, 599, 598, 597, 596}, "q=&order=newest": {600, 599, 598, 597, 596}, "q=&order=other": {600, 599, 598, 597, 596},
		"q=&order=oldest": {1, 2, 3, 6, 100},
	} {
		got := search(query)
		if len(got.Results) != 500 {
			t.Fatalf("%s: %d results", query, len(got.Results))
		}
		for i, number := range want {
			if r := got.Results[i]; r.PackNumber != number || r.UpdatedAt != int64(number) {
				t.Fatalf("%s: result %d is %+v, not pack %d", query, i, r, number)
			}
		}
	}
	if got := f.request("GET", "/api/xdcc/search?q=old.four", "", "", 200); !strings.Contains(got, `"updatedAt":6`) {
		t.Fatal(got)
	}
	// A bot on two networks lists both channels, also while one is selected.
	_, err = f.db.SaveMessagesBatch([]models.Message{{NetworkID: third.ID, Target: "#ZOMBIE-WAREZ", DetectedPacks: []models.Pack{{Bot: "Elsewhere", PackNumber: 2, Filename: "both.zip"}}}})
	must(t, err)
	for query, count := range map[string]int{"bot=elsewhere": 2, "bot=Elsewhere&channel=%23ZOMBIE-WAREZ&networkId=" + third.ID: 1} {
		got := search(query)
		if len(got.Results) != count || len(got.NetworkChannels) != 2 || !slices.Contains(got.NetworkChannels, elsewhere[0]) || !slices.Contains(got.NetworkChannels, elsewhere[1]) {
			t.Fatalf("%s: %d results, network channels %v", query, len(got.Results), got.NetworkChannels)
		}
	}
	if got := f.request("GET", "/api/xdcc/search?channel=%23none", "", "", 200); !strings.Contains(got, `"bots":[]`) {
		t.Fatal(got)
	}
}

func TestWebSocketDisconnectGrace(t *testing.T) {
	f := setup(t, "", "", "")
	api := f.server.Config.Handler.(*Server)
	h := api.hub
	if h.disconnectGrace != 15*time.Second {
		t.Fatal(h.disconnectGrace)
	}
	h.disconnectGrace = 200 * time.Millisecond
	cleared := make(chan struct{}, 3)
	h.OnAllDisconnected = func() {
		f.irc.ClearArchiveCache()
		cleared <- struct{}{}
	}
	connect := func() *websocket.Conn {
		t.Helper()
		ws, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(f.server.URL, "http")+"/ws", nil)
		must(t, err)
		t.Cleanup(func() { ws.Close() })
		must(t, ws.SetReadDeadline(time.Now().Add(5*time.Second)))
		_, _, err = ws.ReadMessage()
		must(t, err)
		return ws
	}
	disconnect := func(ws *websocket.Conn, remaining int) {
		t.Helper()
		must(t, ws.Close())
		for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); {
			h.mu.Lock()
			count, armed := len(h.clients), h.disconnectTimer != nil
			h.mu.Unlock()
			if count == remaining {
				if armed != (remaining == 0) {
					t.Fatalf("%d clients, timer armed: %v", count, armed)
				}
				return
			}
			time.Sleep(time.Millisecond)
		}
		t.Fatal("client still registered")
	}
	expectWarm := func() {
		t.Helper()
		select {
		case <-cleared:
			t.Fatal("unexpected archive cache flush")
		case <-time.After(2 * h.disconnectGrace):
		}
	}
	first, second := connect(), connect()
	disconnect(first, 1)
	disconnect(second, 0)
	reconnected := connect()
	expectWarm()
	disconnect(reconnected, 0)
	select {
	case <-cleared:
	case <-time.After(2 * time.Second):
		t.Fatal("archive cache was not flushed")
	}
	disconnect(connect(), 0)
	api.Close()
	expectWarm()
}

func TestDebugSettings(t *testing.T) {
	f := setup(t, "", "", "")
	api := f.server.Config.Handler.(*Server)
	save := func(on string) { f.request("PATCH", "/api/settings", `{"debugLogEnabled":`+on+`}`, "", 200) }
	save("true")
	first := api.debug.Path()
	if v := f.request("GET", "/api/config", "", "", 200); !strings.Contains(v, `"debugLogDir":"`+api.cfg.DebugLogDir+`"`) || !strings.Contains(v, `"debugLogFile":"`+first+`"`) || !strings.Contains(v, `"defaultCtcpVersion":"`+models.DefaultCTCPVersion+`"`) {
		t.Fatal(v)
	}
	api.debug.Log("TEST", "", "first case")
	save("true")
	save("false")
	read := func(path string) string { data, err := os.ReadFile(path); must(t, err); return string(data) }
	if s := read(first); !strings.Contains(s, "first case") || !strings.HasSuffix(s, "stopped (manual off)\n") {
		t.Fatal(s)
	}
	save("true")
	api.debug.Log("TEST", "", "%s", strings.Repeat("x", 512))
	must(t, api.debug.Close()) // Wait for the asynchronous limit callback.
	active, err := f.db.ActiveAlerts()
	must(t, err)
	if f.db.Settings().DebugLogEnabled || len(active) != 1 || active[0].Category != "debug" || !strings.Contains(active[0].Message, api.debug.Path()) {
		t.Fatal(active)
	}
	save("true")
	if s := read(api.debug.Path()); strings.Contains(s, "first case") || !strings.Contains(read(first), "first case") || !f.db.Settings().DebugLogEnabled {
		t.Fatal(s)
	}
	active, err = f.db.ActiveAlerts()
	must(t, err)
	if len(active) != 0 {
		t.Fatal(active)
	}
}
