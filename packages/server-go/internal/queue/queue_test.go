package queue

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"webircchat/internal/alerts"
	"webircchat/internal/config"
	"webircchat/internal/db"
	"webircchat/internal/dcc"
	"webircchat/internal/models"
	"webircchat/internal/yamlstore"
)

type fake struct {
	mu     sync.Mutex
	ready  bool
	events []string
	calls  []string
}

func (f *fake) push(kind string, data any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	text, _ := json.Marshal(data)
	f.events = append(f.events, kind+" "+string(text))
}
func (f *fake) Ready(string, string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.ready
}
func (f *fake) setReady(ready bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ready = ready
}
func (f *fake) Say(_, nick, text string) error {
	f.call(nick + ": " + text)
	return nil
}
func (f *fake) CTCP(_, nick, text string) error {
	f.call(nick + " CTCP " + text)
	return nil
}
func (f *fake) OnTransferStarted(_, bot string)   { f.call("started " + bot) }
func (f *fake) OnTransferCompleted(_, bot string) { f.call("completed " + bot) }
func (f *fake) Connect(string) error              { f.call("connect"); return nil }
func (f *fake) Join(_, channel string) error {
	f.call("join " + channel)
	return nil
}
func (f *fake) call(s string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, s)
}
func (f *fake) take() (events, calls string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	events, calls = strings.Join(f.events, "\n"), strings.Join(f.calls, ",")
	f.events, f.calls = nil, nil
	return events, calls
}

type fixture struct {
	*Queue
	t    *testing.T
	dir  string
	conf config.Config
	fake *fake
	net  string
}

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func (f *fixture) open() {
	f.t.Helper()
	d, err := db.Open(f.conf)
	check(f.t, err)
	files, err := yamlstore.Open(f.dir, f.t.TempDir())
	check(f.t, err)
	f.Queue, err = New(d, files, f.fake, alerts.New(d, f.fake.push), f.fake.push, dcc.New(f.conf.DownloadDir, f.conf.IncompleteDir))
	check(f.t, err)
	f.setRetryDelay(0)
	f.setCloseDelay(0)
}

func (f *fixture) setCloseDelay(d time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ChatCloseDelay = d
}

func (f *fixture) setRetryDelay(d time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.retryDelay = d
}

func (f *fixture) restart() {
	f.t.Helper()
	f.Close()
	check(f.t, f.db.Close())
	f.open()
}

func setup(t *testing.T) *fixture {
	t.Helper()
	c, err := config.Load()
	check(t, err)
	c.ConfigDir, c.DownloadDir, c.IncompleteDir = t.TempDir(), filepath.Join(t.TempDir(), "downloads"), filepath.Join(t.TempDir(), "incomplete")
	f := &fixture{t: t, dir: c.ConfigDir, conf: c, fake: &fake{}}
	f.open()
	t.Cleanup(func() { f.Close(); f.db.Close() })
	n, err := f.db.SaveNetwork("", config.Patch{"host": []byte(`"irc.test"`)})
	check(t, err)
	f.net = n.ID
	return f
}

func (f *fixture) add(pack int) models.Transfer {
	f.t.Helper()
	v, err := f.Enqueue(Request{NetworkID: f.net, Channel: "#a", Bot: "Bot", PackNumber: pack})
	check(f.t, err)
	return v
}

func (f *fixture) file() string {
	f.t.Helper()
	data, err := os.ReadFile(filepath.Join(f.dir, "downloads-queue.yml"))
	check(f.t, err)
	return string(data)
}

func TestEnqueue(t *testing.T) {
	f := setup(t)
	_, err := f.db.Message(models.Message{NetworkID: f.net, Target: "#a", DetectedPacks: []models.Pack{{Bot: "Bot", PackNumber: 7, Filename: "indexed.zip", Size: "2K"}}})
	check(t, err)
	v := f.add(7)
	if v.Filename != "indexed.zip" || *v.TotalBytes != 2048 || v.Status != "queued" || v.ID == "" || v.AutoResume {
		t.Fatal(v)
	}
	if !strings.Contains(f.file(), "indexed.zip") {
		t.Fatal(f.file())
	}
	events, calls := f.fake.take()
	if !strings.HasPrefix(events, "transfer_update {") || calls != "connect,started Bot" {
		t.Fatal(events, calls)
	}
	f.fake.setReady(true)
	v, err = f.Enqueue(Request{NetworkID: f.net, Channel: "#a", Bot: "Bot", PackNumber: 7, Filename: " mine.zip "})
	check(t, err)
	if _, calls = f.fake.take(); v.Filename != "mine.zip" || calls != "connect,join #a,started Bot,Bot: xdcc send #7" {
		t.Fatal(v, calls)
	}
	for _, r := range []Request{{NetworkID: f.net, Bot: "Bot"}, {NetworkID: f.net, PackNumber: 1}, {NetworkID: "x", Bot: "Bot", PackNumber: 1}, {NetworkID: f.net, Bot: "a b", PackNumber: 1}, {NetworkID: f.net, Bot: "b", Channel: "#a,#b", PackNumber: 1}} {
		if _, err = f.Enqueue(r); err == nil {
			t.Error(r)
		}
	}
	if len(f.Transfers()) != 2 {
		t.Fatal(f.Transfers())
	}
}

func TestTransitions(t *testing.T) {
	f := setup(t)
	id := f.add(1).ID
	f.add(2)
	step := func(name string, fn func(string) (models.Transfer, error), want string) {
		t.Helper()
		v, err := fn(id)
		check(t, err)
		if v.Status != want {
			t.Fatalf("%s: %+v", name, v)
		}
	}
	bad := func(fn func(string) (models.Transfer, error)) {
		t.Helper()
		if _, err := fn(id); err == nil {
			t.Fatal("expected an error")
		}
	}
	bad(f.Retry)
	step("pause", f.Pause, "paused")
	step("pause again", f.Pause, "paused")
	f.fake.take()
	step("resume", f.Resume, "queued")
	if _, calls := f.fake.take(); calls != "connect,join #a" {
		t.Fatal(calls)
	}
	step("cancel", f.Cancel, "cancelled")
	step("pause cancelled", f.Pause, "cancelled")
	if strings.Contains(f.file(), id) {
		t.Fatal(f.file())
	}
	enable := func(id string) (models.Transfer, error) { return f.SetAutoResume(id, true) }
	bad(enable)
	step("retry", f.Retry, "queued")
	step("auto resume", enable, "queued")
	if !strings.Contains(f.file(), "autoResume: true") {
		t.Fatal(f.file())
	}
	check(t, f.SetAutoResumeAll(true))
	if strings.Contains(f.file(), "autoResume: false") {
		t.Fatal(f.file())
	}
	for _, v := range f.Transfers() {
		_, err := f.Pause(v.ID)
		check(t, err)
	}
	f.fake.take()
	check(t, f.ResumeAll())
	if _, calls := f.fake.take(); calls != "connect,join #a" {
		t.Fatal("must connect once", calls)
	}
	f.mu.Lock()
	check(t, f.update(0, func(v *models.Transfer) { v.Status = "completed" }))
	f.unlock()
	check(t, f.Clear())
	if events, _ := f.fake.take(); !strings.Contains(events, `transfer_removed "`+id+`"`) || len(f.Transfers()) != 1 {
		t.Fatal(events)
	}
	bad(f.Transfer)
	bad(f.Resume)
	if f.Remove(id) == nil {
		t.Fatal("removed twice")
	}
	check(t, f.Remove(f.Transfers()[0].ID))
	saved, err := f.db.Transfers()
	check(t, err)
	if len(saved) != 0 || f.Transfers() == nil {
		t.Fatal(saved)
	}
}

func TestAlertsResolve(t *testing.T) {
	f := setup(t)
	for name, fn := range map[string]func(string) error{
		"Cancelled": func(id string) error { _, err := f.Cancel(id); return err },
		"Removed":   f.Remove,
		"Retrying": func(id string) error {
			f.mu.Lock()
			check(t, f.update(len(f.items)-1, func(v *models.Transfer) { v.Status = "failed" }))
			f.unlock()
			_, err := f.Retry(id)
			return err
		},
	} {
		id := f.add(1).ID
		f.alerts.Raise(alerts.Details{Key: "xdcc:" + id}, 0)
		check(t, fn(id))
		list, err := f.alerts.List()
		check(t, err)
		if list[0].Status != "resolved" || *list[0].ResolutionNote != name {
			t.Fatal(name, list[0])
		}
		check(t, f.alerts.Purge(nil, true))
	}
}

func TestRestart(t *testing.T) {
	f := setup(t)
	keep, auto, removed := f.add(1).ID, f.add(2).ID, f.add(3).ID
	_, err := f.SetAutoResume(auto, true)
	check(t, err)
	status := func() string {
		var out []string
		for _, v := range f.Transfers() {
			out = append(out, fmt.Sprintf("%d:%s", v.PackNumber, v.Status))
		}
		return strings.Join(out, " ")
	}
	// A download that was running when the server stopped.
	f.mu.Lock()
	check(t, f.update(1, func(v *models.Transfer) { v.Status, v.SpeedBps = "downloading", 5 }))
	f.unlock()
	f.restart()
	if got := status(); got != "1:paused 2:queued 3:paused" {
		t.Fatal(got)
	}
	// Edits made while stopped: drop one entry and add another without an ID.
	path := filepath.Join(f.dir, "downloads-queue.yml")
	text := fmt.Sprintf("# mine\ndownloads:\n - {id: %s, networkId: %s, bot: Bot, packNumber: 1}\n - {id: %s, networkId: %s, bot: Bot, packNumber: 2, autoResume: true}\n", keep, f.net, auto, f.net)
	check(t, os.WriteFile(path, []byte(text+fmt.Sprintf(" - {networkId: %s, bot: New, packNumber: 9}\n - {networkId: gone, bot: New, packNumber: 9}\n", f.net)), 0600))
	f.restart()
	if got := status(); got != "1:paused 2:queued 3:cancelled 9:paused" {
		t.Fatal(got)
	}
	if strings.Contains(f.file(), removed) || !strings.Contains(f.file(), "New") {
		t.Fatal(f.file())
	}
	check(t, f.Remove(f.Transfers()[3].ID))
	// An accurate file keeps the user's comments.
	check(t, os.WriteFile(path, []byte(text), 0600))
	f.restart()
	if f.file() != text {
		t.Fatal(f.file())
	}
	// A broken file pauses everything and is left for correction.
	check(t, os.WriteFile(path, []byte("downloads: ["), 0600))
	f.restart()
	if got := status(); got != "1:paused 2:paused 3:cancelled" || f.file() != "downloads: [" {
		t.Fatal(got)
	}
	check(t, os.Remove(path))
	f.restart()
	if got := status(); got != "1:cancelled 2:cancelled 3:cancelled" {
		t.Fatal(got)
	}
}

func TestUpgradeWithoutQueueFile(t *testing.T) {
	f := setup(t)
	f.add(1)
	check(t, f.files.RemoveQueue())
	raw, err := sql.Open("sqlite", filepath.Join(f.dir, "webircchat.db"))
	check(t, err)
	_, err = raw.Exec("PRAGMA user_version = 0") // v1 before downloads-queue.yml
	check(t, err)
	check(t, raw.Close())
	f.restart()
	if v := f.Transfers()[0]; v.Status != "paused" || !strings.Contains(f.file(), v.ID) {
		t.Fatal(v)
	}
}

func TestImport(t *testing.T) {
	f := setup(t)
	items, err := f.Import("ircs://new.test/a,b\n/msg Bot xdcc batch 1-3\n!Other xdcc ssend #9", Request{Filename: "ignored"})
	check(t, err)
	if len(items) != 4 || items[0].Channel != "#a" || items[3].Bot != "Other" || items[0].Filename != "" {
		t.Fatal(items)
	}
	networks, err := f.db.Networks()
	check(t, err)
	if len(networks) != 2 {
		t.Fatal(networks)
	}
	n, err := f.db.Network(items[0].NetworkID)
	check(t, err)
	if n.Host != "new.test" || n.Port != 6697 || !n.TLS || !n.AutoConnect || strings.Join(n.AutoJoin, ",") != "#a,#b" {
		t.Fatal(n)
	}
	// The same URL extends the saved network.
	items, err = f.Import("ircs://NEW.test/b,c", Request{})
	check(t, err)
	n, err = f.db.Network(n.ID)
	check(t, err)
	if items == nil || len(items) != 0 || strings.Join(n.AutoJoin, ",") != "#a,#b,#c" {
		t.Fatal(items, n)
	}
	items, err = f.Import("xdcc send 5", Request{NetworkID: f.net, Bot: "Def", Channel: "#x", Filename: "one.zip"})
	check(t, err)
	if len(items) != 1 || items[0].Bot != "Def" || items[0].Filename != "one.zip" || items[0].NetworkID != f.net || items[0].Channel != "#x" {
		t.Fatal(items)
	}
	count := len(f.Transfers())
	for text, r := range map[string]Request{
		"/msg Bot xdcc send 1":                  {},
		"xdcc send 1":                           {NetworkID: f.net},
		"/msg Bot xdcc send 2":                  {NetworkID: "unknown"},
		"irc://h:99999/a\n/msg B xdcc send 1":   {},
		"irc://unsaved/a\n/msg Bot xdcc send 2": {NetworkID: "unknown"},
	} {
		if _, err = f.Import(text, r); err == nil {
			t.Error(text)
		}
	}
	networks, err = f.db.Networks()
	check(t, err)
	if len(f.Transfers()) != count || len(networks) != 2 {
		t.Fatal(networks)
	}
}

func TestOffers(t *testing.T) {
	f := setup(t)
	later := time.Now().Add(time.Minute).UnixMilli()
	offer := func(id string, expires int64) {
		f.AddOffer(models.PendingDccOffer{ID: id, NetworkID: f.net, Bot: "Bot", Filename: id + ".zip", ExpiresAt: expires})
	}
	offer("a", later)
	offer("b", later)
	v, err := f.Accept("a")
	check(t, err)
	if v.PackNumber != 0 || v.Filename != "a.zip" || v.Status != "queued" {
		t.Fatal(v)
	}
	if _, err = f.Accept("a"); err == nil {
		t.Fatal("accepted twice")
	}
	check(t, f.Reject("b"))
	events, _ := f.fake.take()
	for _, want := range []string{"pending_offer {", `offer_removed "a"`, `offer_removed "b"`} {
		if !strings.Contains(events, want) {
			t.Fatal(events)
		}
	}
	if o := f.Offers(); o == nil || len(o) != 0 {
		t.Fatal(o)
	}
	offer("c", time.Now().Add(30*time.Millisecond).UnixMilli())
	for deadline := time.Now().Add(5 * time.Second); len(f.Offers()) > 0; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("offer did not expire")
		}
	}
	if _, err = f.Accept("c"); err == nil {
		t.Fatal("accepted an expired offer")
	}
	if _, err = f.Retry(v.ID); err == nil {
		t.Fatal("retried an offer")
	}
}

func TestRemoveNetworkAndReset(t *testing.T) {
	f := setup(t)
	other, err := f.db.SaveNetwork("", config.Patch{"host": []byte(`"other"`)})
	check(t, err)
	f.add(1)
	_, err = f.Enqueue(Request{NetworkID: other.ID, Bot: "Bot", PackNumber: 1})
	check(t, err)
	f.AddOffer(models.PendingDccOffer{ID: "a", NetworkID: f.net, ExpiresAt: time.Now().Add(time.Minute).UnixMilli()})
	check(t, f.RemoveNetwork(f.net))
	if len(f.Transfers()) != 1 || len(f.Offers()) != 0 || strings.Contains(f.file(), f.net) {
		t.Fatal(f.Transfers())
	}
	check(t, f.Reset())
	if _, err = os.Stat(filepath.Join(f.dir, "downloads-queue.yml")); !errors.Is(err, os.ErrNotExist) || len(f.Transfers()) != 0 {
		t.Fatal(err)
	}
}

func TestConcurrentQueue(t *testing.T) {
	f := setup(t)
	var wg sync.WaitGroup
	for w := range 4 {
		wg.Go(func() {
			for i := range 10 {
				v, err := f.Enqueue(Request{NetworkID: f.net, Bot: "Bot", PackNumber: w*10 + i + 1})
				if err == nil && i%2 == 0 {
					err = f.Remove(v.ID)
				} else if err == nil {
					_, err = f.Pause(v.ID)
				}
				if err != nil {
					t.Error(err)
				}
				f.Transfers()
				f.Tick()
			}
		})
	}
	wg.Wait()
	entries, err := f.files.LoadQueue()
	check(t, err)
	if len(entries) != 20 || len(f.Transfers()) != 20 {
		t.Fatal(len(entries))
	}
}

func TestCheckDuplicate(t *testing.T) {
	f := setup(t)
	file := filepath.Join(t.TempDir(), "renamed.zip")
	check(t, os.WriteFile(file, nil, 0600))
	folder := t.TempDir()
	older, newer := int64(1), int64(2)
	transfer := models.Transfer{NetworkID: f.net, Bot: "Bot", PackNumber: 7, Filename: "archive.zip", Status: "completed", LocalPath: &file, CompletedAt: &older}
	f.mu.Lock()
	f.items = append(f.items, transfer)
	transfer.LocalPath, transfer.CompletedAt = &folder, &newer
	f.items = append(f.items, transfer)
	f.mu.Unlock()
	req := DuplicateCheckRequest{NetworkID: f.net, Bot: "BOT", PackNumber: 7}
	if got := f.CheckDuplicate(req); !got.Duplicate || got.ExistingPath != folder || got.CompletedAt == nil || *got.CompletedAt != newer {
		t.Fatal(got)
	}
	check(t, os.Remove(folder))
	if got := f.CheckDuplicate(DuplicateCheckRequest{Filename: "ARCHIVE.ZIP"}); !got.Duplicate || got.ExistingPath != file || got.Filename != "archive.zip" {
		t.Fatal(got)
	}
	check(t, os.Remove(file))
	if got := f.CheckDuplicate(req); got.Duplicate {
		t.Fatal(got)
	}
}

func TestCheckDuplicatePackIndex(t *testing.T) {
	f := setup(t)
	_, err := f.db.Message(models.Message{NetworkID: f.net, Target: "#a", DetectedPacks: []models.Pack{{Bot: "Bot", PackNumber: 7, Filename: "indexed.zip"}}})
	check(t, err)
	check(t, os.MkdirAll(f.conf.DownloadDir, 0755))
	path := filepath.Join(f.conf.DownloadDir, "indexed.zip")
	check(t, os.WriteFile(path, nil, 0600))
	if got := f.CheckDuplicate(DuplicateCheckRequest{NetworkID: f.net, Bot: "Bot", PackNumber: 7}); !got.Duplicate || got.ExistingPath != path || got.CompletedAt != nil {
		t.Fatal(got)
	}
}
