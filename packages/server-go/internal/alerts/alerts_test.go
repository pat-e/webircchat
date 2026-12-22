package alerts

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"webircchat/internal/config"
	"webircchat/internal/db"
	"webircchat/internal/models"
)

type recorder struct {
	mu     sync.Mutex
	events []string
}

func (r *recorder) push(kind string, data any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	text, _ := json.Marshal(data)
	r.events = append(r.events, kind+" "+string(text))
}

func (r *recorder) take() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	events := r.events
	r.events = nil
	return events
}

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func setup(t *testing.T) (*Manager, *db.DB, *recorder) {
	c, err := config.Load()
	check(t, err)
	c.ConfigDir = t.TempDir()
	d, err := db.Open(c)
	check(t, err)
	r := &recorder{}
	m := New(d, r.push)
	t.Cleanup(func() { m.Close(); d.Close() })
	return m, d, r
}

func all(t *testing.T, m *Manager) []models.Alert {
	t.Helper()
	v, err := m.List()
	check(t, err)
	return v
}

func TestLifecycle(t *testing.T) {
	m, _, r := setup(t)
	issue := Details{Key: "chan:n:#a", Category: "channel", NetworkID: "n", NetworkName: "Net", Target: "#a", Title: "Cannot join", Message: "invite only"}
	m.Raise(issue, 0)
	first := all(t, m)[0]
	issue.Message = "banned"
	m.Raise(issue, 0)
	m.Raise(Details{Key: "other", Title: "Global", Message: "text"}, 0)
	list := all(t, m)
	var a models.Alert
	for _, v := range list {
		if v.Key == issue.Key {
			a = v
		}
	}
	if len(list) != 2 || a.ID != first.ID || a.Count != 2 || a.Message != "banned" || a.CreatedAt != first.CreatedAt || *a.NetworkID != "n" || a.ResolvedAt != nil {
		t.Fatal(list)
	}
	events := r.take()
	if len(events) != 6 || !strings.HasPrefix(events[0], "alert_update {") || events[3] != `error "Net: banned"` || !strings.Contains(events[4], `"networkId":null`) || events[5] != `error "Global: text"` {
		t.Fatal(events)
	}
	check(t, m.ResolveMatching(func(d Details) bool { return d.NetworkID == "n" }, "Connected"))
	check(t, m.ResolveByKey("missing", ""))
	events = r.take()
	if len(events) != 1 || !strings.Contains(events[0], `"status":"resolved","resolutionNote":"Connected"`) {
		t.Fatal(events)
	}
	// A resolved key starts a new alert.
	m.Raise(issue, 0)
	if list = all(t, m); len(list) != 3 {
		t.Fatal(list)
	}
	for _, v := range list {
		if v.Status == "active" && v.Key == issue.Key {
			check(t, m.Ack(v.ID))
			check(t, m.Ack(v.ID))
		}
	}
	r.take()
	check(t, m.AckAll())
	if events = r.take(); len(events) != 1 || !strings.Contains(events[0], `"acknowledged"`) {
		t.Fatal(events)
	}
}

func TestDelay(t *testing.T) {
	m, _, r := setup(t)
	const delay = 60 * time.Millisecond
	for _, key := range []string{"cancelled", "resolved", "purged"} {
		m.Raise(Details{Key: key}, delay)
	}
	m.CancelPending("cancelled")
	check(t, m.ResolveByKey("resolved", ""))
	check(t, m.Purge(nil, true))
	r.take()
	start := time.Now()
	m.Raise(Details{Key: "kept", Message: "old"}, delay)
	time.Sleep(delay / 2)
	m.Raise(Details{Key: "kept", Message: "new"}, time.Hour)
	for len(all(t, m)) == 0 && time.Since(start) < 5*time.Second {
		time.Sleep(5 * time.Millisecond)
	}
	list := all(t, m)
	if len(list) != 1 || list[0].Message != "new" || list[0].Count != 1 {
		t.Fatal(list)
	}
	m.Raise(Details{Key: "kept"}, delay)
	m.Raise(Details{Key: "kept"}, 0) // replaces the delayed one
	m.Raise(Details{Key: "closed"}, delay)
	m.Close()
	time.Sleep(2 * delay)
	if list = all(t, m); len(list) != 1 || list[0].Count != 2 {
		t.Fatal(list)
	}
}

func TestPurge(t *testing.T) {
	m, d, r := setup(t)
	now := time.Now().UnixMilli()
	const day = 86400000
	for id, a := range map[string]models.Alert{
		"active": {Status: "active", UpdatedAt: now - 90*day},
		"recent": {Status: "resolved", UpdatedAt: now - 29*day},
		"old":    {Status: "acknowledged", UpdatedAt: now - 31*day},
	} {
		a.ID = id
		check(t, d.SaveAlert(a))
	}
	days := 30
	check(t, m.Purge(&days, false))
	if list := all(t, m); len(list) != 2 {
		t.Fatal(list)
	}
	check(t, m.Purge(nil, false))
	if list := all(t, m); len(list) != 1 || list[0].ID != "active" {
		t.Fatal(list)
	}
	r.take()
	check(t, m.Purge(&days, true))
	if events := r.take(); len(events) != 1 || events[0] != "alerts_sync []" {
		t.Fatal(events)
	}
}

func TestCap(t *testing.T) {
	m, d, r := setup(t)
	for i := range 500 {
		check(t, d.SaveAlert(models.Alert{ID: fmt.Sprint(i), Status: "resolved", UpdatedAt: int64(i)}))
	}
	m.Raise(Details{Key: "new"}, 0)
	list := all(t, m)
	if len(list) != 500 || list[0].Key != "new" || list[499].ID != "1" {
		t.Fatal(len(list), list[499])
	}
	if events := r.take(); len(events) != 3 || !strings.HasPrefix(events[1], "alerts_sync [") {
		t.Fatal(len(events))
	}
	m.Raise(Details{Key: "new"}, 0)
	if events := r.take(); len(events) != 2 {
		t.Fatal(events)
	}
}

func TestExport(t *testing.T) {
	m, d, _ := setup(t)
	note := "Joined"
	check(t, d.SaveAlert(models.Alert{ID: "a", Status: "active", Title: "Down", Message: "closed", NetworkName: "Net", Count: 3, CreatedAt: 1, UpdatedAt: 2000}))
	check(t, d.SaveAlert(models.Alert{ID: "b", Status: "resolved", Title: "Join", Message: "full", NetworkName: "Net", Target: "#a", Count: 1, UpdatedAt: 1000, ResolutionNote: &note}))
	text, err := m.ExportText()
	check(t, err)
	_, body, _ := strings.Cut(text, "Z\n")
	want := `
CURRENT ALERTS

1970-01-01T00:00:00.001Z [active] Down ×3
Net
closed
Updated 1970-01-01T00:00:02.000Z

HISTORY

1970-01-01T00:00:00.000Z [resolved] Join ×1
Net / #a
full
Updated 1970-01-01T00:00:01.000Z
Joined
`
	if !strings.HasPrefix(text, "webircchat Alerts\nExported 2") || body != want {
		t.Fatal(text)
	}
}

func TestConcurrentRaise(t *testing.T) {
	m, _, _ := setup(t)
	var wg sync.WaitGroup
	for i := range 40 {
		wg.Go(func() {
			m.Raise(Details{Key: "same"}, time.Duration(i%2)*time.Millisecond)
			m.CancelPending("other")
		})
	}
	wg.Wait()
	if list := all(t, m); len(list) != 1 {
		t.Fatal(list)
	}
}
