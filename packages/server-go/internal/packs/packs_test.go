package packs

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"webircchat/internal/models"
)

func check(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func announce(network, channel, bot string, number int, name, size string, at int64) Announcement {
	return Announcement{NetworkID: network, Channel: channel, Timestamp: at, Packs: []models.Pack{{Bot: bot, PackNumber: number, Filename: name, Size: size}}}
}

// all lists the packs in a fixed order, and checks that every part of the index
// agrees with them.
func all(t testing.TB, x *Index) []string {
	t.Helper()
	out := []string{}
	groups, bots := map[uint32]int{}, map[botKey]int{}
	for slot, p := range x.packs {
		g := x.groups[p.group]
		owner := botKey{g.network, Fold(g.bot)}
		groups[p.group]++
		bots[owner]++
		if x.bots[owner][p.number] != uint32(slot) || g.slots[p.number] != uint32(slot) || x.groupIDs[g.groupKey] != p.group || p.folded() != Fold(p.name()) {
			t.Fatalf("pack %d is not indexed: %+v", slot, p)
		}
		out = append(out, fmt.Sprint(g.groupKey, p.number, p.name(), p.size.Value(), p.updatedAt))
	}
	for id, g := range x.groups {
		if g.n != groups[uint32(id)] || (g.n == 0) != slices.Contains(x.free, uint32(id)) {
			t.Fatalf("group %d has %d packs, not %d", id, groups[uint32(id)], g.n)
		}
	}
	if len(x.groupIDs) != len(groups) || len(x.bots) != len(bots) {
		t.Fatal("leftover groups or bots", x.groupIDs, x.bots)
	}
	for owner, n := range bots {
		if len(x.bots[owner]) != n {
			t.Fatal("leftover numbers", owner)
		}
	}
	slices.Sort(out)
	return out
}

func random(x *Index, steps int) {
	pick := func(from ...string) string { return from[rand.IntN(len(from))] }
	for i := range steps {
		network, channel, bot := pick("n1", "n2", "n3"), pick("#a", "#A", "#b"), pick("Bot", "bot", "Zwei", "[x]")
		switch rand.IntN(40) {
		case 0:
			x.Drop(Facet{NetworkID: network, Channel: channel, Bot: bot}, pick("", "#b"), 1+rand.IntN(3))
		case 1:
			x.PruneBot(network, bot, pick("", "#a"), 1+rand.IntN(3))
		case 2:
			x.Apply([]Announcement{{NetworkID: network, Channel: channel, Nuked: fmt.Sprint("Some.Release-", rand.IntN(9))}})
		case 3:
			x.RemoveNetworks(func(id string) bool { return id != "n3" })
		default:
			x.Apply([]Announcement{announce(network, channel, bot, rand.IntN(50), fmt.Sprintf("Some.Release-%d%s", rand.IntN(9), pick("", ".mkv", "Ä.zip")), pick("", "1G", "700M"), int64(i)*time.Hour.Milliseconds())})
		}
	}
}

func TestSnapshotRoundTrip(t *testing.T) {
	dir := t.TempDir()
	x, err := Open(dir, 0)
	if !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	for range 30 {
		random(x, 100)
		check(t, x.Save())
		y, err := Open(dir, 0)
		check(t, err)
		if got, want := all(t, y), all(t, x); !slices.Equal(got, want) {
			t.Fatalf("got %q, want %q", got, want)
		}
		if rand.IntN(2) == 0 {
			x = y
		}
	}
	files, err := os.ReadDir(dir)
	check(t, err)
	if len(files) != 1 {
		t.Fatal(files)
	}
}

func TestSaveOnlyWhenChanged(t *testing.T) {
	dir := t.TempDir()
	x, _ := Open(dir, 0)
	file := filepath.Join(dir, FileName)
	written := func() bool {
		t.Helper()
		check(t, x.Save())
		_, err := os.Stat(file)
		os.Remove(file)
		return err == nil
	}
	day := refreshAfter.Milliseconds()
	for i, step := range []struct {
		change func()
		want   bool
	}{
		{func() {}, true}, // There was no file.
		{func() {}, false},
		{func() { x.Apply([]Announcement{announce("n", "#a", "Bot", 1, "file", "1G", 0)}) }, true},
		{func() { x.Apply([]Announcement{announce("n", "#a", "BOT", 1, "file", "1G", day-1)}) }, false},
		{func() { x.Apply([]Announcement{announce("n", "#a", "Bot", 1, "file", "1G", day)}) }, true},
		{func() { x.Apply([]Announcement{announce("n", "#b", "Bot", 1, "file", "1G", day)}) }, true},
		{func() { x.Apply([]Announcement{announce("n", "#b", "Bot", 2, "", "1G", day)}) }, false},
		{func() { x.Apply([]Announcement{{NetworkID: "n", Channel: "#b", Nuked: "other"}}) }, false},
		{func() { x.PruneBot("n", "Bot", "#a", 9) }, false},
		{func() { x.Drop(Facet{NetworkID: "n", Channel: "#b", Bot: "Bot"}, "#a", 9) }, true},
		{func() { x.RemoveNetworks(func(string) bool { return true }) }, false},
		{func() { x.PruneBot("n", "Bot", "#A", 9) }, true},
		{func() { check(t, x.Reset()) }, false},
	} {
		if step.change(); written() != step.want {
			t.Errorf("step %d: want %t", i, step.want)
		}
	}
}

func TestDamagedSnapshots(t *testing.T) {
	dir := t.TempDir()
	x, _ := Open(dir, 0)
	random(x, 2000)
	check(t, x.Save())
	file := filepath.Join(dir, FileName)
	good, err := os.ReadFile(file)
	check(t, err)
	pack := func(content string) []byte {
		var b bytes.Buffer
		z := gzip.NewWriter(&b)
		z.Write([]byte(content))
		z.Close()
		return b.Bytes()
	}
	flipped := slices.Clone(good)
	flipped[len(good)/2] ^= 4
	for name, data := range map[string][]byte{
		"empty": nil, "truncated": good[:len(good)/2], "no checksum": good[:len(good)-8], "flipped": flipped, "text": []byte("not gzip"),
		"newer format": pack("WIRCPACK\x02\x00\x00"), "no counts": pack(magic), "extra": pack(magic + "\x00\x00\x00"),
		"huge count": pack(magic + "\xff\xff\xff\xff\xff\xff\xff\xff\x7f"), "huge string": pack(magic + "\x01\xff\xff\xff\xff\x7f"),
		"unknown group": pack(magic + "\x00\x01\x00\x02\x02\x00\x01a"), "duplicate": pack(magic + "\x01\x01n\x01c\x01b\x02\x00\x02\x02\x00\x01a\x00\x00\x00\x00\x01a"),
	} {
		check(t, os.WriteFile(file, data, 0644))
		check(t, os.WriteFile(file+".tmp", data, 0644))
		y, err := Open(dir, 0)
		if err == nil || y.Len() != 0 || len(all(t, y)) != 0 {
			t.Errorf("%s: %v, %d packs", name, err, y.Len())
		}
		if _, err := os.Stat(file + ".tmp"); err == nil {
			t.Error("unfinished file is still there")
		}
		// It works, and replaces the file.
		y.Apply([]Announcement{announce("n", "#a", "Bot", 1, "file", "", 1)})
		check(t, y.Save())
		if y, err = Open(dir, 0); err != nil || y.Len() != 1 {
			t.Fatal(name, err)
		}
	}
}

func TestFailedSaveKeepsTheOldFile(t *testing.T) {
	dir := t.TempDir()
	x, _ := Open(dir, 0)
	x.Apply([]Announcement{announce("n", "#a", "Bot", 1, "file", "", 1)})
	check(t, x.Save())
	x.Apply([]Announcement{announce("n", "#a", "Bot", 2, "file", "", 1)})
	block := filepath.Join(dir, FileName+".tmp")
	check(t, os.Mkdir(block, 0755))
	if x.Save() == nil {
		t.Fatal("no error")
	}
	check(t, os.Remove(block))
	if y, err := Open(dir, 0); err != nil || y.Len() != 1 {
		t.Fatal(err)
	}
	check(t, x.Save()) // The failure did not mark it as saved.
	if y, err := Open(dir, 0); err != nil || y.Len() != 2 {
		t.Fatal(err)
	}
}

func TestOldestPacksAreEvicted(t *testing.T) {
	dir := t.TempDir()
	x, _ := Open(dir, 1000)
	order := rand.Perm(5000)
	for _, i := range order {
		x.Apply([]Announcement{announce("n", "#a", fmt.Sprint("Bot", i%7), i, fmt.Sprint("file", i), "", int64(i))})
		if x.Len() > 1000 {
			t.Fatal(x.Len())
		}
	}
	all(t, x)
	if x.Len() < 990 {
		t.Fatal(x.Len())
	}
	for i := 5000 - 990; i < 5000; i++ {
		if _, _, known := x.Info("n", fmt.Sprint("BOT", i%7), i); !known {
			t.Fatal("evicted a newer pack", i)
		}
	}
	// A lower limit applies to an existing snapshot.
	check(t, x.Save())
	y, err := Open(dir, 100)
	check(t, err)
	if y.Len() != 99 {
		t.Fatal(y.Len())
	}
	if found, err := y.Search(t.Context(), SearchOptions{}); err != nil || found[0].PackNumber != 4999 || found[98].PackNumber != 4901 {
		t.Fatal(found, err)
	}
	all(t, y)
}

func TestNewestFirst(t *testing.T) {
	x, _ := Open(t.TempDir(), 0)
	times := rand.Perm(3000)
	for i, at := range times {
		x.Apply([]Announcement{announce("n", "#a", "Bot", i, "file", "", int64(at/3))}) // Some at the same time.
	}
	found, err := x.Search(t.Context(), SearchOptions{Query: "file"})
	check(t, err)
	if len(found) != MaxResults || found[0].UpdatedAt != 999 {
		t.Fatal(len(found))
	}
	for i, r := range found[1:] {
		if p := found[i]; p.UpdatedAt < r.UpdatedAt || p.UpdatedAt == r.UpdatedAt && p.PackNumber >= r.PackNumber {
			t.Fatal(p, r)
		}
	}
	if last := found[MaxResults-1].UpdatedAt; last != 999-MaxResults/3 {
		t.Fatal(last)
	}
}

func TestOldestFirst(t *testing.T) {
	x, _ := Open(t.TempDir(), 0)
	for i, at := range rand.Perm(3000) {
		x.Apply([]Announcement{announce("n", "#a", "Bot", i, "file", "", int64(at/3))}) // Three have no time.
	}
	found, err := x.Search(t.Context(), SearchOptions{Query: "file", Oldest: true})
	check(t, err)
	if len(found) != MaxResults || found[0].UpdatedAt != 1 {
		t.Fatal(len(found))
	}
	for i, r := range found[1:] {
		if p := found[i]; p.UpdatedAt > r.UpdatedAt || p.UpdatedAt == r.UpdatedAt && p.PackNumber >= r.PackNumber {
			t.Fatal(p, r)
		}
	}
	if last := found[MaxResults-1].UpdatedAt; last != 1+MaxResults/3 {
		t.Fatal(last)
	}

	// Packs without a time come last in both orders.
	x, _ = Open(t.TempDir(), 0)
	for number, at := range []int64{0, 20, 10} {
		x.Apply([]Announcement{announce("n", "#a", "Bot", number, "file", "", at)})
	}
	for oldest, want := range map[bool][]int64{false: {20, 10, 0}, true: {10, 20, 0}} {
		found, err := x.Search(t.Context(), SearchOptions{Oldest: oldest})
		check(t, err)
		got := []int64{}
		for _, r := range found {
			got = append(got, r.UpdatedAt)
		}
		if !slices.Equal(got, want) {
			t.Fatalf("oldest %v: got %v, want %v", oldest, got, want)
		}
	}
}

// expiring ends after a number of checks, in the middle of a search.
type expiring struct {
	context.Context
	checks int
}

func (c *expiring) Err() error {
	if c.checks--; c.checks < 0 {
		return context.Canceled
	}
	return nil
}

func TestSearchStops(t *testing.T) {
	x, _ := Open(t.TempDir(), 0)
	for i := range 5 * checkEvery {
		x.Apply([]Announcement{announce("n", "#a", "Bot", i, "file", "", 1)})
	}
	ctx := &expiring{Context: t.Context(), checks: 2}
	if found, err := x.Search(ctx, SearchOptions{Query: "absent"}); err != context.Canceled || found != nil || ctx.checks != -2 {
		t.Fatal(err, ctx.checks)
	}
}

func TestSpellings(t *testing.T) {
	x, _ := Open(t.TempDir(), 0)
	x.Apply([]Announcement{
		announce("n", "#a", "Bot", 1, "one", "", 1), announce("n", "#a", "BOT", 2, "two", "", 2), announce("n", "#A", "bot", 3, "three", "", 3),
		announce("n", "#a", "bOT", 1, "one again", "", 4), // The pack keeps its bot.
	})
	if got := fmt.Sprint(x.Facets()); got != "[{n #A bot 1} {n #a Bot 2}]" {
		t.Fatal(got)
	}
	found, err := x.Search(t.Context(), SearchOptions{Bot: "bot", Channels: []ChannelRef{{"n", "#a"}, {"other", "#A"}}})
	check(t, err)
	if len(found) != 2 || found[0].Bot != "Bot" || found[0].Filename != "one again" || found[1].Bot != "BOT" {
		t.Fatal(found)
	}
	if Fold("ÄbC\xff") != "Äbc\xff" {
		t.Fatal(Fold("ÄbC\xff"))
	}
}

// Announcements, searches and snapshots run at the same time.
func TestConcurrentUse(t *testing.T) {
	dir := t.TempDir()
	x, _ := Open(dir, 500)
	var wg sync.WaitGroup
	for range 3 {
		wg.Go(func() { random(x, 2000) })
		wg.Go(func() {
			for range 200 {
				found, err := x.Search(t.Context(), SearchOptions{Query: "release !mkv"})
				if err != nil || slices.ContainsFunc(found, func(r models.SearchResult) bool { return strings.Contains(r.Filename, "mkv") }) {
					t.Error(err)
				}
				x.Facets()
			}
		})
	}
	wg.Go(func() {
		for range 50 {
			if err := x.Save(); err != nil {
				t.Error(err)
			}
		}
	})
	wg.Wait()
	check(t, x.Save())
	y, err := Open(dir, 500)
	check(t, err)
	if !slices.Equal(all(t, x), all(t, y)) {
		t.Fatal("snapshot differs")
	}
}

func BenchmarkIndex(b *testing.B) {
	dir := b.TempDir()
	x, _ := Open(dir, 0)
	list := make([]Announcement, 420_000)
	for i := range list {
		list[i] = announce("n", fmt.Sprintf("#packs%d", i%20), fmt.Sprintf("Bot%d", i%400), i, fmt.Sprintf("Some.Series.Name.%d.S%02dE%02d.1080p.WEB.x264-GRP%d.mkv", i/100, i%10, i%24, i%7), "1.4G", int64(i))
	}
	x.Apply(list)
	for _, q := range []string{"", "1080p", "name.777 s03", "e1 s0", "!x264", "absent"} {
		b.Run("search/"+q, func(b *testing.B) {
			for b.Loop() {
				if _, err := x.Search(b.Context(), SearchOptions{Query: q}); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
	b.Run("repeat", func(b *testing.B) {
		for i := 0; b.Loop(); i++ {
			x.Apply(list[i%len(list):][:1])
		}
	})
	b.Run("save", func(b *testing.B) {
		for b.Loop() {
			x.generation++
			check(b, x.Save())
		}
	})
	b.Run("load", func(b *testing.B) {
		for b.Loop() {
			_, err := Open(dir, 0)
			check(b, err)
		}
	})
}

func TestRemovePack(t *testing.T) {
	x, _ := Open(t.TempDir(), 0)
	x.Apply([]Announcement{
		announce("n", "#a", "Bot", 1, "one", "", 1), announce("n", "#b", "Bot", 2, "two", "", 1),
		announce("n", "#a", "Other", 1, "other", "", 1), announce("m", "#a", "Bot", 1, "network", "", 1),
	})
	generation := x.generation
	if x.RemovePack("n", "Bot", 3) || x.RemovePack("n", "Nobody", 1) || x.RemovePack("x", "Bot", 1) || x.generation != generation {
		t.Fatal("removed an unknown pack")
	}
	if !x.RemovePack("n", "bOT", 1) || x.RemovePack("n", "Bot", 1) || x.generation == generation {
		t.Fatal("not removed once")
	}
	if got := all(t, x); len(got) != 3 {
		t.Fatal(got)
	}
	// In the order of the messages: announced again after its removal.
	x.Apply([]Announcement{{NetworkID: "n", Channel: "#a", Bot: "Other", Removed: 1}, announce("n", "#a", "Bot", 1, "again", "", 2),
		announce("n", "#a", "Bot", 5, "gone", "", 2), {NetworkID: "n", Channel: "#a", Bot: "Bot", Removed: 5}})
	got := all(t, x)
	if len(got) != 3 || !strings.Contains(got[0], "network") || !strings.Contains(got[1], "again") || !strings.Contains(got[2], "two") {
		t.Fatal(got)
	}
}

func TestPruneOlderThan(t *testing.T) {
	dir := t.TempDir()
	x, _ := Open(dir, 0)
	for i := range 100 {
		// Pack 0 has no time.
		x.Apply([]Announcement{announce("n", fmt.Sprint("#", i%3), fmt.Sprint("Bot", i/10), i, "file", "", int64(i))})
	}
	check(t, x.Save())
	if n := x.PruneOlderThan(1); n != 0 || x.generation != x.saved {
		t.Fatal(n)
	}
	if n := x.PruneOlderThan(75); n != 74 || x.generation == x.saved {
		t.Fatal(n)
	}
	if got := all(t, x); len(got) != 26 {
		t.Fatal(got)
	}
	if _, _, known := x.Info("n", "Bot0", 0); !known {
		t.Fatal("removed a pack without a time")
	}
	if _, _, known := x.Info("n", "Bot7", 75); !known {
		t.Fatal("removed a pack at the cutoff")
	}
	check(t, x.Save())
	x, err := Open(dir, 0)
	check(t, err)
	if got := all(t, x); len(got) != 26 {
		t.Fatal(got)
	}
}
