package httpapi

import (
	"encoding/json"
	"fmt"
	"net/http"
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
	"webircchat/internal/irc"
	"webircchat/internal/models"
	"webircchat/internal/queue"
)

func call[T any](f fixture, method, path, body string) T {
	f.t.Helper()
	var v T
	must(f.t, json.Unmarshal([]byte(f.request(method, path, body, "", 200)), &v))
	return v
}

// network creates a network and optionally marks it connected.
func (f fixture) network(connected bool) string {
	f.t.Helper()
	n := call[models.PublicNetwork](f, "POST", "/api/networks", `{"host":"irc.test","nick":"me"}`)
	if connected {
		must(f.t, f.irc.SetStatus(n.ID, irc.Connected))
	}
	return n.ID
}

type events struct {
	*websocket.Conn
	t *testing.T
}

func (f fixture) dial() events {
	f.t.Helper()
	ws, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(f.server.URL, "http")+"/ws", nil)
	must(f.t, err)
	f.t.Cleanup(func() { ws.Close() })
	e := events{ws, f.t}
	e.next("init_state")
	return e
}

func (e events) next(kind string) string {
	e.t.Helper()
	for {
		must(e.t, e.SetReadDeadline(time.Now().Add(5*time.Second)))
		var event struct {
			Type string
			Data json.RawMessage
		}
		if err := e.ReadJSON(&event); err != nil {
			e.t.Fatalf("waiting for %s: %v", kind, err)
		}
		if event.Type == kind {
			return string(event.Data)
		}
	}
}

func TestExternalAuth(t *testing.T) {
	f := setup(t, "", "", "")
	for header, want := range map[string]string{"X-Authentik-Username": "Authentik", "Cf-Access-Authenticated-User-Email": "Cloudflare Access", "Remote-User": "Reverse proxy", "X-Other": ""} {
		r, err := http.NewRequest("GET", f.server.URL+"/api/config", nil)
		must(t, err)
		r.Header.Set(header, "someone")
		res, err := f.server.Client().Do(r)
		must(t, err)
		var v map[string]any
		must(t, json.NewDecoder(res.Body).Decode(&v))
		res.Body.Close()
		if v["externalAuth"] != want || v["authEnabled"] != false || v["configDir"] != f.files.Dir {
			t.Error(header, v)
		}
	}
}

func TestNewRoutesNeedAuth(t *testing.T) {
	f := setup(t, "", "", "secret")
	for _, route := range []string{"GET /api/alerts", "GET /api/alerts/export", "GET /api/extract-passwords", "PUT /api/extract-passwords", "GET /api/custom-filters", "PUT /api/custom-filters", "POST /api/reset",
		"POST /api/networks/x/send", "POST /api/networks/x/export", "POST /api/networks/x/clear", "GET /api/networks/x/buffers", "GET /api/xdcc/transfers", "POST /api/xdcc/channel-request", "POST /api/xdcc/import", "DELETE /api/xdcc/transfers/x"} {
		method, path, _ := strings.Cut(route, " ")
		f.request(method, path, "", "", 401)
	}
}

func TestAlertRoutes(t *testing.T) {
	f := setup(t, "", "", "")
	ws := f.dial()
	f.alerts.Raise(alerts.Details{Key: "a", Category: "system", NetworkName: "Net", Target: "#a", Title: "One", Message: "first"}, 0)
	f.alerts.Raise(alerts.Details{Key: "b", Category: "system", Title: "Two", Message: "second"}, 0)
	list := call[[]models.Alert](f, "GET", "/api/alerts", "")
	if len(list) != 2 || !strings.Contains(ws.next("alert_update"), `"key":"a"`) || ws.next("error") != `"Net: first"` {
		t.Fatal(list)
	}
	id := list[slices.IndexFunc(list, func(a models.Alert) bool { return a.Key == "a" })].ID
	if got := f.request("POST", "/api/alerts/"+id+"/ack", "", "", 200); strings.TrimSpace(got) != `{"ok":true}` {
		t.Fatal(got)
	}
	r, err := f.server.Client().Get(f.server.URL + "/api/alerts/export")
	must(t, err)
	r.Body.Close()
	if r.Header.Get("Content-Type") != "text/plain; charset=utf-8" || r.Header.Get("Content-Disposition") != `attachment; filename="webircchat-alerts.txt"` {
		t.Fatal(r.Header)
	}
	text := f.request("GET", "/api/alerts/export", "", "", 200)
	if strings.Index(text, "Two") > strings.Index(text, "HISTORY") || !strings.Contains(text, "[acknowledged] One ×1\nNet / #a\nfirst") {
		t.Fatal(text)
	}
	for _, body := range []string{"", "[]", `{"olderThanDays":0}`, `{"olderThanDays":1.5}`, `{"olderThanDays":"1"}`, `{"includeActive":null}`} {
		f.request("POST", "/api/alerts/purge", body, "", 400)
	}
	f.request("POST", "/api/alerts/purge", `{"olderThanDays":30}`, "", 200)
	if list = call[[]models.Alert](f, "GET", "/api/alerts", ""); len(list) != 2 {
		t.Fatal(list)
	}
	f.request("POST", "/api/alerts/purge", `{"olderThanDays":null}`, "", 200)
	if list = call[[]models.Alert](f, "GET", "/api/alerts", ""); len(list) != 1 || list[0].Key != "b" {
		t.Fatal(list)
	}
	f.request("POST", "/api/alerts/ack-all", "", "", 200)
	if list = call[[]models.Alert](f, "GET", "/api/alerts", ""); list[0].Status != "acknowledged" {
		t.Fatal(list)
	}
	f.request("POST", "/api/alerts/purge", `{"includeActive":true}`, "", 200)
	if got := f.request("GET", "/api/alerts", "", "", 200); strings.TrimSpace(got) != "[]" {
		t.Fatal(got)
	}
}

func TestPasswordRoutes(t *testing.T) {
	f := setup(t, "", "", "")
	type file struct {
		Content, Path string
		Count         int
	}
	path := filepath.Join(f.files.Dir, "extract-passwords.txt")
	if v := call[file](f, "GET", "/api/extract-passwords", ""); v != (file{Path: path}) {
		t.Fatal(v)
	}
	want := file{Content: "#change_me\n\nexample.org  \n#change_me\n", Path: path, Count: 2}
	for _, method := range []string{"PUT", "PATCH"} {
		if v := call[file](f, method, "/api/extract-passwords", `{"content":"#change_me\r\n\nexample.org  \n#change_me"}`); v != want {
			t.Fatal(v)
		}
	}
	if v := call[file](f, "GET", "/api/extract-passwords", ""); v != want {
		t.Fatal(v)
	}
	for _, body := range []string{"{}", `{"content":null}`, `{"content":5}`, `{"content":"` + strings.Repeat("x", 1_000_001) + `"}`} {
		f.request("PUT", "/api/extract-passwords", body, "", 400)
	}
}

func TestNetworkActions(t *testing.T) {
	f := setup(t, "", "", "")
	id := f.network(false)
	path := "/api/networks/" + id
	if s := call[models.NetworkState](f, "POST", path+"/connect", ""); s.Status != "connecting" || s.NetworkID != id {
		t.Fatal(s)
	}
	f.request("POST", path+"/send", `{"target":"#a","text":"hi"}`, "", 400)
	must(t, f.irc.SetStatus(id, irc.Connected))
	must(t, f.irc.SetJoined(id, "#a", true))
	must(t, f.irc.Log(id, "#a", "privmsg", "bob", "me!"))
	f.request("POST", path+"/send", `{"target":"#a","text":"hi there"}`, "", 200)
	if lines := f.wire.take(); !slices.Equal(lines, []string{"PRIVMSG #a :hi there"}) {
		t.Fatal(lines)
	}
	history := call[[]models.Message](f, "GET", path+"/messages?target=%23a", "")
	if len(history) != 2 || history[1].Text != "hi there" || history[1].FromNick != "me" {
		t.Fatal(history)
	}
	buffers := call[[]models.BufferState](f, "GET", path+"/buffers", "")
	channels := call[[]models.BufferState](f, "GET", path+"/channels", "")
	if len(buffers) != 2 || buffers[0].Target != "*status" || len(channels) != 1 || channels[0].Mentions != 1 {
		t.Fatal(buffers, channels)
	}
	f.request("POST", path+"/read", `{"target":"#a"}`, "", 200)
	if channels = call[[]models.BufferState](f, "GET", path+"/channels", ""); channels[0].Unread != 0 {
		t.Fatal(channels)
	}
	for _, body := range []string{"", `{"target":"#a"}`, `{"text":"x"}`, `{"target":"a b","text":"x"}`, `{"target":"#a","text":"a\nb"}`, `{"target":"#a","text":"/bogus"}`} {
		f.request("POST", path+"/send", body, "", 400)
	}
	f.request("POST", path+"/read", `{"target":""}`, "", 400)
	if s := call[models.NetworkState](f, "POST", path+"/disconnect", ""); s.Status != "disconnected" || s.Buffers[1].Joined {
		t.Fatal(s)
	}
	if got := f.request("GET", path+"/channels", "", "", 200); strings.TrimSpace(got) != "[]" {
		t.Fatal(got)
	}
	for _, route := range []string{"POST connect", "POST disconnect", "GET buffers", "GET channels"} {
		method, name, _ := strings.Cut(route, " ")
		if got := f.request(method, "/api/networks/unknown/"+name, "", "", 400); !strings.Contains(got, `"error":"Unknown network"`) {
			t.Fatal(got)
		}
	}
	f.request("DELETE", "/api/networks/unknown", "", "", 400)
}

func TestDeleteNetwork(t *testing.T) {
	f := setup(t, "", "", "")
	id := f.network(false)
	f.request("POST", "/api/xdcc/transfers", `{"networkId":"`+id+`","bot":"Bot","packNumber":1}`, "", 200)
	f.queue.AddOffer(models.PendingDccOffer{ID: "o", NetworkID: id, ExpiresAt: time.Now().Add(time.Minute).UnixMilli()})
	f.alerts.Raise(alerts.Details{Key: "x", NetworkID: id}, 0)
	f.request("DELETE", "/api/networks/"+id, "", "", 200)
	s := call[models.State](f, "GET", "/api/state", "")
	if len(s.Networks)+len(s.States)+len(s.Transfers)+len(s.Offers) != 0 || s.Alerts[0].Status != "resolved" || *s.Alerts[0].ResolutionNote != "Network removed" {
		t.Fatal(s)
	}
	f.request("GET", "/api/networks/"+id+"/buffers", "", "", 400)
}

func TestAutoConnect(t *testing.T) {
	f := setup(t, "", "", "")
	n := call[models.PublicNetwork](f, "POST", "/api/networks", `{"host":"a","autoConnect":true}`)
	if s, err := f.irc.State(n.ID); err != nil || s.Status != "connecting" {
		t.Fatal(s, err)
	}
}

func TestNickServRoute(t *testing.T) {
	f := setup(t, "", "", "")
	id := f.network(false)
	path := "/api/networks/" + id + "/nickserv"
	perform := func(want ...string) {
		t.Helper()
		n, err := f.db.Network(id)
		must(t, err)
		if !slices.Equal(n.PerformCommands, want) {
			t.Fatal(n.PerformCommands)
		}
	}
	const old = `"/mode me +x","/msg nickserv identify old"," msg NickServ IDENTIFY older"`
	f.request("PATCH", "/api/networks/"+id, `{"performCommands":[`+old+`]}`, "", 200)
	if got := f.request("POST", path, `{"action":"identify","password":"pw"}`, "", 400); !strings.Contains(got, "Network disconnected") {
		t.Fatal(got)
	}
	must(t, f.irc.SetStatus(id, irc.Connected))
	for _, body := range []string{"{}", `{"action":"drop","password":"x"}`, `{"action":"identify"}`, `{"action":"identify","useDefaultPassword":true}`, `{"action":"identify","password":"a\nb"}`, `{"action":"verify"}`, `{"action":"identify","password":"x","savePerform":"no"}`} {
		f.request("POST", path, body, "", 400)
	}
	if lines := f.wire.take(); len(lines) != 0 {
		t.Fatal(lines)
	}
	f.request("POST", path, `{"action":"identify","password":"once","savePerform":false}`, "", 200)
	f.request("POST", path, `{"action":"verify","code":"42"}`, "", 200)
	perform("/mode me +x", "/msg nickserv identify old", " msg NickServ IDENTIFY older")
	if f.db.Settings().DefaultNickServPassword != "" {
		t.Fatal("saved defaults without a request")
	}
	ws := f.dial()
	f.request("POST", path, `{"action":"register","password":" secret1 ","email":" me@example.org ","saveAsDefault":true}`, "", 200)
	perform("/mode me +x", "/msg NickServ IDENTIFY secret1")
	v := ws.next("settings_update")
	s := f.db.Settings()
	if strings.Contains(v, "secret1") || !strings.Contains(v, `"hasDefaultNickServPassword":true`) || s.DefaultNickServEmail != "me@example.org" || s.DefaultNickServPassword != "secret1" {
		t.Fatal(v, s)
	}
	f.request("POST", path, `{"action":"identify","useDefaultPassword":true}`, "", 200)
	if lines := f.wire.take(); !slices.Equal(lines, []string{"PRIVMSG NickServ :IDENTIFY once", "PRIVMSG NickServ :VERIFY REGISTER me 42", "PRIVMSG NickServ :REGISTER secret1 me@example.org", "PRIVMSG NickServ :IDENTIFY secret1"}) {
		t.Fatal(lines)
	}
	if got := f.request("GET", "/api/networks/"+id+"/messages?target=NickServ", "", "", 200); strings.Contains(got, "secret1") || strings.Count(got, "********") != 4 {
		t.Fatal(got)
	}
}

func TestTransferRoutes(t *testing.T) {
	f := setup(t, "", "", "")
	id := f.network(false)
	const base = "/api/xdcc/transfers"
	v := call[models.Transfer](f, "POST", base, `{"networkId":"`+id+`","channel":"#a","bot":"Bot","packNumber":5,"filename":"x.zip"}`)
	if v.Status != "queued" || v.Filename != "x.zip" || v.Channel != "#a" {
		t.Fatal(v)
	}
	one := base + "/" + v.ID
	for _, step := range []struct{ method, path, body, want string }{
		{"GET", one, "", `"status":"queued"`},
		{"POST", one + "/pause", "", `"status":"paused"`},
		{"POST", one + "/resume", "", `"status":"queued"`},
		{"PATCH", one, `{"autoResume":true}`, `"autoResume":true`},
		{"POST", base + "/auto-resume", `{"enabled":false}`, `{"ok":true}`},
		{"GET", base, "", `"autoResume":false`},
		{"POST", one + "/pause", "", `"status":"paused"`},
		{"POST", base + "/resume-all", "", `{"ok":true}`},
		{"POST", one + "/cancel", "", `"status":"cancelled"`},
		{"POST", one + "/retry", "", `"status":"queued"`},
		{"POST", base + "/clear", "", `{"ok":true}`},
		{"GET", base, "", v.ID},
		{"DELETE", one, "", `{"ok":true}`},
	} {
		if got := f.request(step.method, step.path, step.body, "", 200); !strings.Contains(got, step.want) {
			t.Fatal(step, got)
		}
	}
	if got := f.request("GET", base, "", "", 200); strings.TrimSpace(got) != "[]" {
		t.Fatal(got)
	}
	for _, path := range []string{"", "/pause", "/resume", "/cancel", "/retry"} {
		method := "POST"
		if path == "" {
			method = "GET"
		}
		if got := f.request(method, one+path, "", "", 400); !strings.Contains(got, "Unknown transfer") {
			t.Fatal(got)
		}
	}
	for _, body := range []string{`{}`, `{"networkId":"` + id + `","bot":"b","packNumber":0}`, `{"networkId":"` + id + `","bot":"b","packNumber":"1"}`, `{"networkId":"` + id + `","bot":"b","packNumber":1.5}`,
		`{"networkId":"x","bot":"b","packNumber":1}`, `{"networkId":"` + id + `","bot":"b","packNumber":1,"channel":null}`, `{"networkId":"` + id + `","bot":"b","packNumber":1,"filename":"a\nb"}`} {
		f.request("POST", base, body, "", 400)
	}
	f.request("PATCH", one, `{}`, "", 400)
	f.request("POST", base+"/auto-resume", `{"enabled":1}`, "", 400)
}

func TestOfferRoutes(t *testing.T) {
	f := setup(t, "", "", "")
	id := f.network(false)
	for _, name := range []string{"a", "b"} {
		f.queue.AddOffer(models.PendingDccOffer{ID: name, NetworkID: id, Bot: "Bot", Filename: name, ExpiresAt: time.Now().Add(time.Minute).UnixMilli()})
	}
	if list := call[[]models.PendingDccOffer](f, "GET", "/api/xdcc/offers", ""); len(list) != 2 {
		t.Fatal(list)
	}
	if v := call[models.Transfer](f, "POST", "/api/xdcc/offers/a/accept", ""); v.Filename != "a" {
		t.Fatal(v)
	}
	f.request("POST", "/api/xdcc/offers/a/accept", "", "", 400)
	f.request("POST", "/api/xdcc/offers/b/reject", "", "", 200)
	if got := f.request("GET", "/api/xdcc/offers", "", "", 200); strings.TrimSpace(got) != "[]" {
		t.Fatal(got)
	}
}

func TestSmartPaste(t *testing.T) {
	f := setup(t, "", "", "")
	got := f.request("POST", "/api/xdcc/parse", `{"text":"irc://h.test/a\nxdcc send 1-2","bot":"Bot"}`, "", 200)
	if strings.TrimSpace(got) != `{"urls":[{"host":"h.test","port":6667,"tls":false,"channels":["#a"]}],"requests":[{"bot":"Bot","packNumber":1},{"bot":"Bot","packNumber":2}]}` {
		t.Fatal(got)
	}
	if got = f.request("POST", "/api/xdcc/parse", `{"text":""}`, "", 200); strings.TrimSpace(got) != `{"urls":[],"requests":[]}` {
		t.Fatal(got)
	}
	ws := f.dial()
	items := call[[]models.Transfer](f, "POST", "/api/xdcc/import", `{"text":"ircs://h.test/a\n/msg Bot xdcc send #4","filename":"f.zip"}`)
	if len(items) != 1 || items[0].Filename != "f.zip" || items[0].Channel != "#a" {
		t.Fatal(items)
	}
	if state := ws.next("init_state"); !strings.Contains(state, `"host":"h.test"`) || !strings.Contains(state, items[0].ID) {
		t.Fatal(state)
	}
	for _, path := range []string{"parse", "import"} {
		for _, body := range []string{"{}", `{"text":"x","bot":"a b"}`, `{"text":"x","filename":"a\nb"}`} {
			f.request("POST", "/api/xdcc/"+path, body, "", 400)
		}
	}
	if got = f.request("POST", "/api/xdcc/import", `{"text":"/msg Bot xdcc send 1"}`, "", 400); !strings.Contains(got, "Select a network") {
		t.Fatal(got)
	}
}

func TestSearchHidesDepartedBots(t *testing.T) {
	f := setup(t, "", "", "")
	id := f.network(true)
	must(t, f.irc.SetJoined(id, "#a", true))
	must(t, f.irc.Log(id, "#a", "privmsg", "Bot", "#1 1x [1M] some_100%.zip"))
	must(t, f.irc.Log(id, "#a", "privmsg", "Gone", "#1 1x [1M] some_other.zip"))
	f.request("GET", "/api/networks/"+id+"/messages?target=%23a", "", "", 200) // flush
	type result struct {
		Results      []models.SearchResult
		TotalIndexed int
	}
	for q, want := range map[string]int{"some zip": 2, "0%25 so": 1, "_1": 1, "zz": 0} {
		if v := call[result](f, "GET", "/api/xdcc/search?q="+strings.ReplaceAll(q, " ", "+"), ""); len(v.Results) != want || v.TotalIndexed != 2 {
			t.Fatal(q, v)
		}
	}
	must(t, f.irc.SetUsers(id, "#a", []models.User{{Nick: "bot"}}))
	if v := call[result](f, "GET", "/api/xdcc/search?q=some", ""); len(v.Results) != 1 || v.Results[0].Bot != "Bot" {
		t.Fatal(v)
	}
}

func TestFactoryReset(t *testing.T) {
	f := setup(t, "", "", "")
	id := f.network(true)
	dir := f.files.Dir
	f.request("PATCH", "/api/ui-prefs", `{"monospace":true}`, "", 200)
	f.request("PATCH", "/api/settings", `{"maxPerBot":9,"defaultNickServPassword":"pw"}`, "", 200)
	f.request("PUT", "/api/extract-passwords", `{"content":"keep"}`, "", 200)
	f.request("POST", "/api/xdcc/transfers", `{"networkId":"`+id+`","bot":"Bot","packNumber":1}`, "", 200)
	f.alerts.Raise(alerts.Details{Key: "x"}, 0)
	must(t, f.irc.Log(id, "#a", "privmsg", "Bot", "#1 1x [1M] pack.zip"))
	must(t, os.WriteFile(filepath.Join(dir, "session.yml"), nil, 0600))
	custom := []byte("presets:\n - {name: Edited, host: edited.test}\n")
	must(t, os.WriteFile(filepath.Join(dir, "presets.yml"), custom, 0600))
	rules, err := os.ReadFile(filepath.Join(dir, "request-rules.yml"))
	must(t, err)
	ws := f.dial()
	f.request("POST", "/api/reset", "", "", 200)
	state := ws.next("init_state")
	for _, want := range []string{`"networks":[]`, `"states":[]`, `"alerts":[]`, `"transfers":[]`, `"offers":[]`, `"maxPerBot":1`, `"hasDefaultNickServPassword":false`, `"monospace":false`, `"uiPrefsInitialized":false`} {
		if !strings.Contains(state, want) {
			t.Errorf("missing %s in %s", want, state)
		}
	}
	for _, name := range []string{"presets_manual.yml", "downloads-queue.yml", "ui.yml", "ui-prefs.yml", "session.yml"} {
		if _, err := os.Lstat(filepath.Join(dir, name)); !os.IsNotExist(err) {
			t.Error(name, err)
		}
	}
	if data, _ := os.ReadFile(filepath.Join(dir, "presets.yml")); string(data) != string(custom) {
		t.Error("presets.yml changed")
	}
	if data, _ := os.ReadFile(filepath.Join(dir, "request-rules.yml")); string(data) != string(rules) {
		t.Error("request-rules.yml changed")
	}
	if got := f.request("GET", "/api/extract-passwords", "", "", 200); !strings.Contains(got, `"content":"keep\n"`) {
		t.Error(got)
	}
	if count, err := f.db.PackCount(); err != nil || count != 0 {
		t.Error(count, err)
	}
	f.network(false) // still usable
}

func TestWebSocketActions(t *testing.T) {
	f := setup(t, "", "", "")
	id := f.network(true)
	must(t, f.irc.Log(id, "#a", "privmsg", "bob", "hi"))
	ws, other := f.dial(), f.dial()
	send := func(text string) {
		t.Helper()
		must(t, ws.WriteMessage(websocket.TextMessage, []byte(text)))
	}
	for body, want := range map[string]string{
		`{`:    "JSON object",
		`[]`:   "JSON object",
		`null`: "JSON object",
		`{}`:   "invalid action",
		`{"type":"bogus","networkId":"n","target":"t"}`:                         "unknown action type",
		`{"type":"send","networkId":"n","target":"t"}`:                          "missing text",
		`{"type":"send","networkId":"n","target":"t","text":null}`:              "invalid text",
		`{"type":"send","networkId":"n","target":"t","text":"a\nb"}`:            "invalid action",
		`{"type":"send","networkId":"n","target":"a b","text":"x"}`:             "invalid action",
		`{"type":"send","networkId":"unknown","target":"t","text":"x"}`:         "Unknown network",
		`{"type":"mark_read","networkId":"unknown","target":"t"}`:               "Unknown network",
		`{"type":"send","networkId":"` + id + `","target":"t","text":"/bogus"}`: "Unknown command",
	} {
		send(body)
		if got := ws.next("error"); !strings.Contains(got, want) {
			t.Errorf("%s: %s", body, got)
		}
	}
	send(`{"type":"send","networkId":"` + id + `","target":"#a","text":"hello"}`)
	send(`{"type":"mark_read","networkId":"` + id + `","target":"#a"}`)
	for _, c := range []events{ws, other} {
		for {
			if strings.Contains(c.next("message"), `"text":"hello"`) {
				break
			}
		}
		if got := c.next("channel_update"); !strings.Contains(got, `"networkId":"`+id+`"`) {
			t.Fatal(got)
		}
		for !strings.Contains(c.next("channel_update"), `"unread":0`) {
		}
	}
	if lines := f.wire.take(); !slices.Equal(lines, []string{"PRIVMSG #a :hello"}) {
		t.Fatal(lines)
	}
}

// Clients that connect or receive snapshots during a burst must end up with
// every update.
func TestSnapshotsDuringUpdates(t *testing.T) {
	f := setup(t, "", "", "")
	id := f.network(true)
	var wg sync.WaitGroup
	const total = 40
	wg.Go(func() {
		for range total {
			if _, err := f.queue.Import("xdcc send 1", queue.Request{NetworkID: id, Bot: "Bot"}); err != nil {
				t.Error(err)
			}
		}
	})
	wg.Go(func() {
		for range 5 {
			f.request("PATCH", "/api/networks/"+id, `{"name":"x"}`, "", 200)
		}
	})
	for range 3 {
		wg.Go(func() {
			ws, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(f.server.URL, "http")+"/ws", nil)
			if err != nil {
				t.Error(err)
				return
			}
			defer ws.Close()
			seen := map[string]bool{}
			first := true
			for len(seen) < total {
				ws.SetReadDeadline(time.Now().Add(20 * time.Second))
				var event struct {
					Type string
					Data json.RawMessage
				}
				if err := ws.ReadJSON(&event); err != nil {
					t.Errorf("saw %d: %v", len(seen), err)
					return
				}
				if first && event.Type != "init_state" {
					t.Error("first event is", event.Type)
				}
				first = false
				switch event.Type {
				case "init_state":
					var s models.State
					if err := json.Unmarshal(event.Data, &s); err != nil {
						t.Error(err)
					}
					clear(seen) // a snapshot replaces the client's list
					for _, v := range s.Transfers {
						seen[v.ID] = true
					}
				case "transfer_update":
					var v models.Transfer
					if err := json.Unmarshal(event.Data, &v); err != nil {
						t.Error(err)
					}
					seen[v.ID] = true
				}
			}
		})
	}
	wg.Wait()
}

func TestChatlogRoutes(t *testing.T) {
	f := setup(t, "", "", "")
	id := f.network(false)
	path := "/api/networks/" + id
	dir := call[map[string]any](f, "GET", "/api/config", "")["chatlogDir"].(string)
	if dir != f.irc.ChatlogDir {
		t.Fatal(dir)
	}
	if got := f.request("POST", path+"/export", `{"target":"#a"}`, "", 200); strings.TrimSpace(got) != `{"ok":true,"filename":"","path":"","messageCount":0}` {
		t.Fatal(got)
	}
	must(t, f.irc.SetStatus(id, irc.Connected))
	must(t, f.irc.SetJoined(id, "#a", true))
	must(t, f.irc.Log(id, "#a", "privmsg", "bob", "hello"))
	v := call[models.ChatlogExport](f, "POST", path+"/export", `{"target":"#a"}`)
	data, err := os.ReadFile(v.Path)
	must(t, err)
	if !v.OK || v.MessageCount != 1 || v.Path != filepath.Join(dir, v.Filename) || !strings.HasSuffix(string(data), "] <bob> hello\n") {
		t.Fatal(v, string(data))
	}
	c := call[models.ClearResult](f, "POST", path+"/clear", `{"target":"#a"}`)
	history := call[[]models.Message](f, "GET", path+"/messages?target=%23a", "")
	if !c.OK || !c.Exported || c.MessageCount != 1 || c.Filename == v.Filename || len(history) != 1 || history[0].Text != "Chat cleared (exported 1 message to "+c.Filename+")" {
		t.Fatal(c, history)
	}
	must(t, f.irc.Log(id, "#a", "privmsg", "bob", "again"))
	if got := f.request("POST", path+"/clear", `{"target":"#a","export":false}`, "", 200); strings.TrimSpace(got) != `{"ok":true,"filename":"","path":"","messageCount":0,"exported":false}` {
		t.Fatal(got)
	}
	channels := call[[]models.BufferState](f, "GET", path+"/channels", "")
	if len(channels) != 1 || channels[0].Unread != 0 || len(f.wire.take()) != 0 {
		t.Fatal(channels)
	}
	for _, body := range []string{"", `{}`, `{"target":""}`, `{"target":"a b"}`, `{"target":null}`} {
		f.request("POST", path+"/export", body, "", 400)
		f.request("POST", path+"/clear", body, "", 400)
	}
	for _, body := range []string{`{"target":"#a","export":null}`, `{"target":"#a","export":"no"}`} {
		f.request("POST", path+"/clear", body, "", 400)
	}
	for _, verb := range []string{"/export", "/clear"} {
		f.request("POST", "/api/networks/unknown"+verb, `{"target":"#a"}`, "", 400)
	}
}

func TestArchiveRoutes(t *testing.T) {
	t.Setenv("HISTORY_LIMIT", "2")
	f := setup(t, "", "", "")
	id := f.network(false)
	path := "/api/networks/" + id + "/archive"
	if got := f.request("GET", path+"/info?target=%23a", "", "", 200); strings.TrimSpace(got) != `{"hasTxt":false,"txtBytes":0,"deepArchives":[]}` {
		t.Fatal(got)
	}
	log := func(from, to int) {
		t.Helper()
		for i := from; i < to; i++ {
			must(t, f.irc.Log(id, "#a", "privmsg", "bob", fmt.Sprint("m", i)))
		}
		// Reading the history saves pending messages.
		if rows := call[[]models.Message](f, "GET", "/api/networks/"+id+"/messages?target=%23a", ""); len(rows) != 2 || rows[0].ID < 1 {
			t.Fatal(rows)
		}
	}
	f.irc.ArchiveMaxBytes = 1
	log(0, 5)
	f.irc.ArchiveMaxBytes = 1 << 20
	log(5, 12)
	info := call[models.ArchiveInfo](f, "GET", path+"/info?target=%23A", "")
	if !info.HasTxt || info.TxtBytes == 0 || len(info.DeepArchives) != 1 || info.DeepArchives[0].Index != 1 || info.DeepArchives[0].Name != "#a.1.gz" || info.DeepArchives[0].Bytes == 0 {
		t.Fatal(info)
	}
	for _, c := range []struct {
		query, label, texts string
		more                bool
		next, total         int
	}{
		{"tier=txt", "#a.txt", "m3 m4 m5 m6 m7 m8 m9", false, 7, 7},
		{"tier=txt&limit=3", "#a.txt", "m7 m8 m9", true, 3, 7},
		{"tier=txt&limit=3&offset=6", "#a.txt", "m3", false, 7, 7},
		{"tier=gz&index=1&limit=2&offset=0", "#a.1.gz", "m1 m2", true, 2, 3},
		{"tier=gz&index=1&limit=2&offset=2", "#a.1.gz", "m0", false, 3, 3},
		{"tier=gz&index=2", "#a.2.gz", "", false, 0, 0},
	} {
		page := call[models.ArchivePage](f, "GET", path+"/messages?target=%23a&"+c.query, "")
		var texts []string
		for _, m := range page.Messages {
			if m.ID >= 0 {
				t.Fatal(m)
			}
			texts = append(texts, m.Text)
		}
		if strings.Join(texts, " ") != c.texts || page.Label != c.label || page.HasMore != c.more || page.NextOffset != c.next || page.TotalLines != c.total {
			t.Fatalf("%s: %+v", c.query, page)
		}
	}
	for _, query := range []string{"", "tier=zip", "tier=gz&index=0", "tier=gz&index=11", "tier=gz&index=x", "tier=txt&offset=-1", "tier=txt&limit=0", "tier=txt&limit=501"} {
		f.request("GET", path+"/messages?target=%23a&"+query, "", "", 400)
	}
	for _, target := range []string{"", "a%20b"} {
		f.request("GET", path+"/info?target="+target, "", "", 400)
		f.request("GET", path+"/messages?tier=txt&target="+target, "", "", 400)
	}
	f.request("GET", "/api/networks/unknown/archive/info?target=%23a", "", "", 400)
	if got := f.request("POST", path+"/unload", `{"target":"#a"}`, "", 200); strings.TrimSpace(got) != `{"ok":true}` {
		t.Fatal(got)
	}
	for _, body := range []string{`{}`, `{"target":""}`, `{"target":"a b"}`} {
		f.request("POST", path+"/unload", body, "", 400)
	}
	f.request("POST", "/api/networks/unknown/archive/unload", `{"target":"#a"}`, "", 400)
}

func TestCheckDuplicate(t *testing.T) {
	f := setup(t, "", "", "")
	const endpoint = "/api/xdcc/check-duplicate"
	item := `{"networkId":"n","bot":"Bot","packNumber":7,"filename":"../file.zip"}`
	path := filepath.Join(f.downloads, "file.zip")
	must(t, os.WriteFile(path, nil, 0600))
	got := call[queue.DuplicateCheckResult](f, "POST", endpoint, item)
	if !got.Duplicate || got.ExistingPath != path || got.Filename != "file.zip" {
		t.Fatal(got)
	}
	batch := call[[]queue.DuplicateCheckResult](f, "POST", endpoint, `{"items":[`+item+`,{"networkId":"n","bot":"Bot","packNumber":8}]}`)
	if len(batch) != 2 || batch[0] != got || batch[1].Duplicate {
		t.Fatal(batch)
	}
	must(t, os.Remove(path))
	if got := call[queue.DuplicateCheckResult](f, "POST", endpoint, item); got.Duplicate {
		t.Fatal(got)
	}
}

func TestCheckDuplicateSavedTransfer(t *testing.T) {
	path := t.TempDir()
	at := int64(123)
	var id string
	f := setup(t, "", "", "", func(d *db.DB) {
		n, err := d.SaveNetwork("", config.Patch{"host": []byte(`"irc.test"`)})
		must(t, err)
		id = n.ID
		must(t, d.SaveTransfer(models.Transfer{ID: "saved", NetworkID: id, Bot: "Bot", PackNumber: 7, Filename: "archive.zip", Status: "completed", LocalPath: &path, CompletedAt: &at}))
	})
	const endpoint = "/api/xdcc/check-duplicate"
	item := `{"networkId":"` + id + `","bot":"bot","packNumber":7}`
	got := call[queue.DuplicateCheckResult](f, "POST", endpoint, item)
	if !got.Duplicate || got.ExistingPath != path || got.CompletedAt == nil || *got.CompletedAt != at {
		t.Fatal(got)
	}
	must(t, os.Remove(path))
	if got := call[queue.DuplicateCheckResult](f, "POST", endpoint, item); got.Duplicate {
		t.Fatal(got)
	}
}
