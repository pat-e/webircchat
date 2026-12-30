package httpapi

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"webircchat/internal/models"
	"webircchat/internal/yamlstore"
)

func TestCustomFilters(t *testing.T) {
	f := setup(t, "", "", "")
	id := f.network(true)
	path := filepath.Join(f.files.Dir, "custom-filters.txt")
	get := func() yamlstore.CustomFilterFile {
		t.Helper()
		return call[yamlstore.CustomFilterFile](f, "GET", "/api/custom-filters", "")
	}
	if v := get(); v != (yamlstore.CustomFilterFile{Path: path}) {
		t.Fatal(v)
	}
	ws, other := f.dial(), f.dial()
	const content = ".:: #MOVIEGODS ::.\r\nnick:!s\nab"
	quoted, _ := json.Marshal(content)
	body := `{"content":` + string(quoted) + `}`
	update := `{"content":` + string(quoted) + `,"count":2}`
	for _, method := range []string{"PUT", "PATCH"} {
		if v := call[yamlstore.CustomFilterFile](f, method, "/api/custom-filters", body); v.Content != content || v.Count != 2 || v.Path != path {
			t.Fatal(v)
		}
		if got := ws.next("custom_filters_update"); got != update {
			t.Fatal(got)
		}
		if got := other.next("custom_filters_update"); got != update {
			t.Fatal(got)
		}
	}
	if data, _ := os.ReadFile(path); string(data) != content {
		t.Fatalf("%q", data)
	}
	for _, bad := range []string{"", "{}", `{"content":null}`, `{"content":1}`, `{"content":"` + strings.Repeat("a", 1_000_001) + `"}`} {
		f.request("PUT", "/api/custom-filters", bad, "", 400)
	}
	state := f.request("GET", "/api/state", "", "", 200)
	if !strings.Contains(state, `"customFilters":`+update) || !strings.Contains(state, `"hideCustomFilters":true`) {
		t.Fatal(state)
	}

	// The rules are live for new messages and for history.
	must(t, f.irc.Log(id, "#a", "privmsg", "bob", "hi"))
	must(t, f.irc.Log(id, "#a", "privmsg", "!S", "me too"))
	rows := func(query string) int {
		t.Helper()
		return len(call[[]models.Message](f, "GET", "/api/networks/"+id+"/messages?target=%23a"+query, ""))
	}
	if rows("") != 2 || rows("&hideFiltered=1") != 1 || rows("&hideFiltered=true") != 1 || rows("&hideFiltered=0") != 2 {
		t.Fatal(rows(""), rows("&hideFiltered=1"))
	}
	if v, err := f.irc.State(id); err != nil || v.Buffers[len(v.Buffers)-1].FilteredUnread != 1 {
		t.Fatal(v, err)
	}
	// Opening the app applies a manual edit, and tells the other tabs.
	must(t, os.WriteFile(path, []byte("nick:bob"), 0600))
	if f.dial().Conn == nil {
		t.Fatal("no connection")
	}
	if got := other.next("custom_filters_update"); got != `{"content":"nick:bob","count":1}` {
		t.Fatal(got)
	}
	if v := call[[]models.Message](f, "GET", "/api/history?networkId="+id+"&target=%23a&hideFiltered=1", ""); len(v) != 1 || v[0].FromNick != "!S" {
		t.Fatal(v)
	}

	// A factory reset keeps the file and the live rules.
	f.request("POST", "/api/reset", "", "", 200)
	if data, _ := os.ReadFile(path); string(data) != "nick:bob" {
		t.Fatalf("%q", data)
	}
	if v := get(); v.Count != 1 || f.files.Filters.Rules().Count() != 1 {
		t.Fatal(v)
	}
	if state = other.next("init_state"); !strings.Contains(state, `"customFilters":{"content":"nick:bob","count":1}`) {
		t.Fatal(state)
	}
}
