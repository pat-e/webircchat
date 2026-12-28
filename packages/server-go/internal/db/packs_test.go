package db

import (
	"context"
	"database/sql"
	_ "embed"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"webircchat/internal/config"
	"webircchat/internal/models"
	"webircchat/internal/packs"
)

//go:embed testdata/v1.2.19-packs.sql
var legacyPacks string

// legacy adds the pack tables of v1.2.19 to a closed database and runs query.
func legacy(t testing.TB, c config.Config, query string) {
	t.Helper()
	old, err := sql.Open("sqlite", filepath.Join(c.ConfigDir, "webircchat.db"))
	check(t, err)
	defer old.Close()
	_, err = old.Exec(legacyPacks + query)
	check(t, err)
}

func hasTable(t testing.TB, d *DB, name string) (exists bool) {
	t.Helper()
	check(t, d.sql.QueryRow("SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE name=?)", name).Scan(&exists))
	return exists
}

func TestPacksMoveOutOfTheDatabase(t *testing.T) {
	c := conf(t)
	d := open(t, c)
	n := network(t, d)
	_, err := d.Message(models.Message{NetworkID: n.ID, Target: "#chat", Text: "kept"})
	check(t, err)
	check(t, d.Close())
	snapshot := filepath.Join(c.ConfigDir, packs.FileName)
	check(t, os.Remove(snapshot))
	const total = 20_000
	legacy(t, c, fmt.Sprintf(`WITH RECURSIVE i(v) AS (SELECT 1 UNION ALL SELECT v+1 FROM i WHERE v<%d)
 INSERT INTO channel_packs(networkId,channel,bot,packNumber,filename,sizeText,sizeBytes,updatedAt)
 SELECT '%s','#packs','Bot'||(v%%10),v,hex(randomblob(30))||'.'||v||'.mkv','1.5G',1610612736,v*1.0 FROM i;
 INSERT INTO channel_packs VALUES(999999,'%s',NULL,NULL,1.0,'odd.zip',NULL,NULL,NULL)`, total, n.ID, n.ID))
	path := filepath.Join(c.ConfigDir, "webircchat.db")
	before, err := os.Stat(path)
	check(t, err)
	for range 2 {
		d = open(t, c)
		if got := packCount(t, d); got != total+1 {
			t.Fatal(got)
		}
		found, err := d.Search("bot3 .19993.")
		check(t, err)
		if len(found) != 1 || found[0].UpdatedAt != 19993 || *found[0].SizeBytes != 1610612736 || found[0].Host != n.Host {
			t.Fatal(found)
		}
		if odd, err := d.Search("odd"); err != nil || len(odd) != 1 || odd[0].Size != nil || odd[0].SizeBytes != nil {
			t.Fatal(odd, err)
		}
		for _, name := range []string{"channel_packs", "pack_search", "pack_search_data", "pack_facets", "pack_facets_insert", "channel_packs_updated"} {
			if hasTable(t, d, name) {
				t.Error(name)
			}
		}
		if rows, err := d.History(n.ID, "#chat", 1<<50, 10); err != nil || len(rows) != 1 || rows[0].Text != "kept" {
			t.Fatal(rows, err)
		}
		if got := pragma(t, d, "integrity_check"); got != "ok" {
			t.Fatal(got)
		}
		after, err := os.Stat(path)
		check(t, err)
		if after.Size() > before.Size()/20 {
			t.Fatal(before.Size(), after.Size())
		}
		check(t, d.Close())
	}
}

// The last start may have been interrupted after it wrote the snapshot, or an
// older version may have run since.
func TestMovedPacksMergeWithSnapshot(t *testing.T) {
	c := conf(t)
	d := open(t, c)
	n := network(t, d)
	addPacks(t, d, n.ID, "#a", "Bot", 5, "snapshot5", "snapshot6")
	check(t, d.Close())
	legacy(t, c, fmt.Sprintf(`INSERT INTO channel_packs(networkId,channel,bot,packNumber,filename,updatedAt)
 VALUES('%[1]s','#a','bot',5,'older5',1),('%[1]s','#a','bot',6,'newer6',100),('%[1]s','#a','bot',7,'new7',1)`, n.ID))
	d = open(t, c)
	if got := names(t, d, ""); !slices.Equal(got, []string{"new7", "newer6", "snapshot5"}) || hasTable(t, d, "channel_packs") {
		t.Fatal(got)
	}
}

// Without a snapshot on disk, the tables have to stay.
func TestPacksStayInTheDatabaseIfTheyCannotBeSaved(t *testing.T) {
	c := conf(t)
	d := open(t, c)
	n := network(t, d)
	check(t, d.Close())
	check(t, os.Remove(filepath.Join(c.ConfigDir, packs.FileName)))
	legacy(t, c, fmt.Sprintf("INSERT INTO channel_packs(networkId,channel,bot,packNumber,filename,updatedAt) VALUES('%s','#a','bot',1,'file.zip',1)", n.ID))
	blocked := filepath.Join(c.ConfigDir, packs.FileName+".tmp", "x")
	check(t, os.MkdirAll(blocked, 0755)) // Neither removable nor a file.
	d = open(t, c)
	if got := names(t, d, "file"); len(got) != 1 || !hasTable(t, d, "channel_packs") {
		t.Fatal(got)
	}
	if d.Close() == nil {
		t.Fatal("no error")
	}
	check(t, os.RemoveAll(filepath.Dir(blocked)))
	d = open(t, c)
	if got := names(t, d, "file"); len(got) != 1 || hasTable(t, d, "channel_packs") {
		t.Fatal(got)
	}
}

func TestPacksSurviveRestart(t *testing.T) {
	c := conf(t)
	d := open(t, c)
	n, gone := network(t, d), network(t, d)
	addPacks(t, d, n.ID, "#a", "Bot", 1, "one.zip", "two.zip")
	addPacks(t, d, gone.ID, "#a", "Bot", 1, "gone.zip")
	check(t, d.Close())
	d = open(t, c)
	if got := names(t, d, ""); len(got) != 3 {
		t.Fatal(got)
	}
	check(t, d.DeleteNetwork(gone.ID))
	addPacks(t, d, n.ID, "#a", "Bot", 3, "lost.zip")
	check(t, d.close()) // Like a crash: the snapshot still has the deleted network.
	d = open(t, c)
	if got := names(t, d, ""); !slices.Equal(got, []string{"one.zip", "two.zip"}) {
		t.Fatal(got)
	}
	file := filepath.Join(c.ConfigDir, packs.FileName)
	check(t, d.Reset())
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Fatal(err)
	}
	check(t, d.Close())
	check(t, os.WriteFile(file, []byte("damaged"), 0644))
	d = open(t, c)
	if got := names(t, d, ""); len(got) != 0 {
		t.Fatal(got)
	}
	addPacks(t, d, network(t, d).ID, "#a", "Bot", 1, "new.zip")
	check(t, d.Close())
	if got := names(t, open(t, c), ""); len(got) != 1 {
		t.Fatal(got)
	}
}

func TestLeftChannelsWaitForSnapshot(t *testing.T) {
	c := conf(t)
	d := open(t, c)
	id := network(t, d).ID
	left := func() int {
		t.Helper()
		channels, err := d.LeftChannels(id)
		check(t, err)
		return len(channels)
	}
	check(t, d.MarkLeft(id, "#a", time.Now()))
	d.ClearLeftOnSave(id, "#a")
	if left() != 1 {
		t.Fatal("forgotten before the snapshot")
	}
	// The user joins again and leaves again before the snapshot.
	check(t, d.ClearLeft(id, "#a"))
	check(t, d.MarkLeft(id, "#a", time.Now()))
	check(t, d.SavePacks())
	if left() != 1 {
		t.Fatal("forgotten too early")
	}
	d.ClearLeftOnSave(id, "#a")
	check(t, d.Close())
	d = open(t, c)
	if left() != 0 {
		t.Fatal("not forgotten")
	}
}

// Everything that happens to packs while the server runs stays in memory.
func TestPacksDoNotWriteToDisk(t *testing.T) {
	c := conf(t)
	d := open(t, c)
	n := network(t, d)
	addPacks(t, d, n.ID, "#a", "Bot", 1, "one.zip", "two.zip", "three.zip")
	state := func() string {
		t.Helper()
		entries, err := os.ReadDir(c.ConfigDir)
		check(t, err)
		out := ""
		for _, e := range entries {
			info, err := e.Info()
			check(t, err)
			out += fmt.Sprintln(e.Name(), info.Size(), info.ModTime().UnixNano())
		}
		return out + pragma(t, d, "data_version") + fmt.Sprint(rows(t, d, "messages"))
	}
	before := state()
	for i := range 6000 {
		d.packs.Apply([]packs.Announcement{{NetworkID: n.ID, Channel: "#a", Timestamp: int64(i), Packs: []models.Pack{{Bot: "Bot", PackNumber: i%5 + 1, Filename: "one.zip"}}}})
	}
	_, err := d.DropPacks(PackFacet{NetworkID: n.ID, Channel: "#a", Bot: "Bot"}, "#b", 1)
	check(t, err)
	_, err = d.PruneBotPacks(n.ID, "Bot", "", 100)
	check(t, err)
	if after := state(); after != before {
		t.Fatalf("%s\n%s", before, after)
	}
}

func TestDailySnapshots(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		s := models.Settings{SettingsFields: models.SettingsFields{PackSnapshotEnabled: true, PackSnapshotTime: "04:10"}}
		changed := make(chan struct{})
		var runs []string
		all := 0
		done := make(chan struct{})
		go func() {
			defer close(done)
			daily(ctx, changed, func() models.Settings { return s }, func() {
				// Old packs are removed even without a snapshot.
				if all++; s.PackSnapshotEnabled {
					runs = append(runs, time.Now().Format("2 15:04"))
				}
			})
		}()
		update := func(enabled bool, clock string) {
			synctest.Wait()
			s.PackSnapshotEnabled, s.PackSnapshotTime = enabled, clock
			changed <- struct{}{}
			synctest.Wait()
		}
		first := time.Now()
		time.Sleep(48 * time.Hour)
		update(true, first.Add(5*time.Minute).Format("15:04"))
		time.Sleep(6 * time.Minute)
		update(false, "04:10")
		time.Sleep(48 * time.Hour)
		update(true, "23:59")
		time.Sleep(24 * time.Hour)
		cancel()
		<-done
		var want []string
		next := nextSnapshot(first, "04:10")
		for _, at := range []time.Time{next, next.AddDate(0, 0, 1), first.Add(48*time.Hour + 5*time.Minute), nextSnapshot(first.Add(96*time.Hour+6*time.Minute), "23:59")} {
			want = append(want, at.Format("2 15:04"))
		}
		if all != len(want)+2 {
			t.Fatal(all)
		}
		if !slices.Equal(runs, want) {
			t.Fatalf("got %q, want %q", runs, want)
		}
	})
}

func TestNextSnapshot(t *testing.T) {
	berlin, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Skip(err)
	}
	const layout = "2006-01-02 15:04:05 -0700"
	for _, c := range []struct{ now, clock, want string }{
		{"2026-06-01 04:09:59 +0200", "04:10", "2026-06-01 04:10:00 +0200"},
		{"2026-06-01 04:10:00 +0200", "04:10", "2026-06-02 04:10:00 +0200"},
		{"2026-12-31 12:00:00 +0100", "00:00", "2027-01-01 00:00:00 +0100"},
		// The clock changes at 02:00 and 03:00. The interval is 23 or 25 hours.
		{"2026-03-28 04:10:00 +0100", "04:10", "2026-03-29 04:10:00 +0200"},
		{"2026-10-24 04:10:00 +0200", "04:10", "2026-10-25 04:10:00 +0100"},
	} {
		now, err := time.Parse(layout, c.now)
		check(t, err)
		if got := nextSnapshot(now.In(berlin), c.clock).Format(layout); got != c.want {
			t.Errorf("%+v: got %s", c, got)
		}
	}
	// 02:30 does not exist on one day and exists twice on another.
	for _, day := range []string{"2026-03-28", "2026-10-24"} {
		now, err := time.ParseInLocation("2006-01-02", day, berlin)
		check(t, err)
		for range 4 {
			next := nextSnapshot(now, "02:30")
			if gap := next.Sub(now); gap <= 0 || gap > 27*time.Hour {
				t.Error(now, next)
			}
			now = next
		}
	}
}

func TestOldPacksAreRemoved(t *testing.T) {
	c := conf(t)
	d := open(t, c)
	n := network(t, d)
	add := func(name string, number, days int) {
		d.packs.Apply([]packs.Announcement{{NetworkID: n.ID, Channel: "#a", Timestamp: time.Now().AddDate(0, 0, -days).UnixMilli(),
			Packs: []models.Pack{{Bot: "Bot", PackNumber: number, Filename: name}}}})
	}
	set := func(body string) {
		t.Helper()
		_, err := d.UpdateSettings(patch(t, body))
		check(t, err)
	}
	expect := func(want ...string) {
		t.Helper()
		got := names(t, d, "")
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Fatalf("got %q, want %q", got, want)
		}
	}
	file := filepath.Join(c.ConfigDir, packs.FileName)
	add("a-new", 1, 1)
	add("b-20", 2, 20)
	add("c-1000", 3, 1000)
	d.maintainPacks() // Off by default.
	expect("a-new", "b-20", "c-1000")
	before, err := os.ReadFile(file)
	check(t, err)
	set(`{"packMaxAgeDays":30,"packSnapshotEnabled":false}`)
	d.maintainPacks()
	expect("a-new", "b-20")
	after, err := os.ReadFile(file)
	check(t, err)
	if !slices.Equal(before, after) {
		t.Fatal("saved with snapshots off")
	}
	set(`{"packMaxAgeDays":14}`)
	check(t, d.Close())
	d = open(t, c) // Also at the start.
	expect("a-new")
	add("b-20", 2, 20)
	set(`{"packSnapshotEnabled":true}`)
	d.maintainPacks()
	check(t, d.close()) // Like a crash, so only the snapshot counts.
	d = open(t, c)
	set(`{"packMaxAgeDays":0}`)
	expect("a-new")
}
