package db

import (
	"context"
	"database/sql"
	"fmt"
	"math/rand/v2"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"webircchat/internal/models"
)

func addPacks(t testing.TB, d *DB, network, target, bot string, first int, names ...string) {
	t.Helper()
	var batch []models.Message
	for i, name := range names {
		batch = append(batch, models.Message{NetworkID: network, Target: target, Timestamp: int64(first + i),
			DetectedPacks: []models.Pack{{Bot: bot, PackNumber: first + i, Filename: name, Size: "1M"}}})
	}
	if _, err := d.SaveMessagesBatch(batch); err != nil {
		t.Fatal(err)
	}
}

func names(t testing.TB, d *DB, q string) []string {
	t.Helper()
	results, err := d.Search(q)
	if err != nil {
		t.Fatalf("%q: %v", q, err)
	}
	out := []string{}
	for _, r := range results {
		out = append(out, r.Filename)
	}
	slices.Sort(out)
	return out
}

func integrity(t *testing.T, d *DB) {
	t.Helper()
	_, err := d.sql.Exec("INSERT INTO pack_search(pack_search,rank) VALUES('integrity-check',1)")
	check(t, err)
}

func TestSearchTerms(t *testing.T) {
	t.Parallel()
	d := open(t, conf(t))
	n := network(t, d)
	addPacks(t, d, n.ID, "#Movies", "Bot|One", 1,
		`Show.S01E02.1080p.mkv`, `Show.S01E03.720p.mkv`, `100%_done\final "cut".zip`, `100x-done-final.zip`, `Ünïcode.Ärger.iso`, `日本語字幕.mkv`)
	for q, want := range map[string]int{
		"show 1080":             1,
		"SHOW mkv s01":          2,
		"show 02":               1, // three or more characters plus a short term
		"e0 72":                 1, // only short terms
		"s":                     6, // matches the channel
		"movies bot|one e02":    1, // terms in different columns
		"show absent":           0,
		"show zz":               0,
		"%":                     1,
		"_":                     1,
		`\`:                     1,
		"0%_":                   1, // special characters inside a trigram
		`_done\fin`:             1,
		"100%":                  1,
		"done%final":            0,
		`"cut"`:                 1,
		`"`:                     1,
		"show OR done":          0, // FTS operators are plain text
		"NEAR(show":             0,
		"filename:show":         0,
		"sho*":                  0,
		"-done":                 1,
		"日本語":                   1,
		"本":                     1,
		"Ünïcode":               1,
		"ünïcode":               0, // LIKE folds ASCII only
		"show show SHOW":        2,
		"sho\x00w":              0,
		"\xff\xfe\xfd":          0,
		"":                      6,
		" \t ":                  6,
		"#movies":               6,
		"show" + "\u00a0" + "e": 2,
		"show !720p":            1,
		"!720P show":            1,
		"show !720p !1080p":     0,
		"!show":                 4, // only an exclusion
		"!sh !10":               2, // short terms
		"!bot|one":              0, // the bot
		"!#movies":              0, // the channel
		"!-done":                5,
		"done !-done":           1,
		"show !show":            0,
		"show !absent":          2,
		"!%":                    5,
		"!":                     0, // plain text
		"sh!ow":                 0,
	} {
		if got := names(t, d, q); len(got) != want {
			t.Errorf("%q: got %q, want %d", q, got, want)
		}
	}
	results, err := d.Search("mkv show")
	check(t, err)
	if results[0].PackNumber != 2 || results[1].PackNumber != 1 || results[0].Host != n.Host || *results[0].Size != "1M" {
		t.Fatal(results)
	}
	if got := names(t, d, strings.Repeat("show s01 ", 30)); len(got) != 2 {
		t.Fatal(got)
	}
	addPacks(t, d, n.ID, "#Movies", "Bot|One", 7, "Mamma.Mia!.mkv")
	if got := names(t, d, "mia! !show"); len(got) != 1 {
		t.Fatal(got)
	}
	// Excluded packs do not use up the result limit.
	busy := make([]string, maxResults)
	for i := range busy {
		busy[i] = fmt.Sprintf("Show.Busy.%d.mkv", i)
	}
	addPacks(t, d, n.ID, "#Movies", "Bot|Two", 100, busy...)
	if got := names(t, d, "show !busy"); len(got) != 2 {
		t.Fatal(got)
	}
}

// Compare indexed results with a scan that applies the definition directly.
func TestSearchMatchesScan(t *testing.T) {
	d := open(t, conf(t))
	n := network(t, d)
	const alphabet = `aAbB1%_\". é`
	runes := []rune(alphabet)
	random := func(length int) string {
		out := make([]rune, length)
		for i := range out {
			out[i] = runes[rand.IntN(len(runes))]
		}
		return string(out)
	}
	files := []string{}
	for range 400 {
		files = append(files, "x"+random(12))
	}
	addPacks(t, d, n.ID, "#c", "zz", 1, files...)
	lower := func(s string) string { // ASCII only, like LIKE
		return strings.Map(func(r rune) rune {
			if r >= 'A' && r <= 'Z' {
				return r + 32
			}
			return r
		}, s)
	}
	defer func(sorted, common, recent int) { sortedPacks, commonTerm, recentPacks = sorted, common, recent }(sortedPacks, commonTerm, recentPacks)
	for i := range 600 {
		// Sort all candidates, walk through them, or try the newest packs first.
		// The last mode also finds maxResults rows never, so it has to fall back.
		mode := []struct{ sorted, common, recent int }{{1000, 4, 4000}, {0, 1, 5}, {0, 400, 5}}[i%3]
		sortedPacks, commonTerm, recentPacks = mode.sorted, mode.common, mode.recent
		q := random(1+rand.IntN(4)) + " " + []string{"", "!"}[i/2%2] + random(1+rand.IntN(4))
		want := []string{}
	next:
		for _, name := range files {
			for _, term := range strings.Fields(q) {
				word, exclude := strings.CutPrefix(term, "!")
				if word == "" {
					word, exclude = term, false
				}
				if strings.Contains(lower(name), lower(word)) == exclude {
					continue next
				}
			}
			want = append(want, name)
		}
		slices.Sort(want)
		if got := names(t, d, q); !slices.Equal(got, want) {
			t.Fatalf("%q: got %q, want %q", q, got, want)
		}
	}
}

func TestSearchIndexFollowsPacks(t *testing.T) {
	d := open(t, conf(t))
	n := network(t, d)
	addPacks(t, d, n.ID, "#a", "Bot", 1, "original.zip", "second.zip")
	addPacks(t, d, n.ID, "#a", "bot", 1, "replaced.zip")
	addPacks(t, d, n.ID, "#a", "Bot", 2, "second.zip") // unchanged
	if len(names(t, d, "original")) != 0 || len(names(t, d, "replaced")) != 1 || len(names(t, d, "second")) != 1 {
		t.Fatal(names(t, d, ""))
	}
	addPacks(t, d, n.ID, "#moved", "Bot", 2, "second.zip")
	if len(names(t, d, "moved")) != 1 || len(names(t, d, "#a second")) != 0 {
		t.Fatal(names(t, d, "moved"))
	}
	integrity(t, d)
	if n, err := d.PruneBotPacks(n.ID, "BOT", "#MOVED", 10); n != 1 || err != nil {
		t.Fatal(n, err)
	}
	if len(names(t, d, "second")) != 0 {
		t.Fatal("pruned pack is indexed")
	}
	other := network(t, d)
	addPacks(t, d, other.ID, "#a", "Bot", 1, "replaced.zip")
	check(t, d.DeleteNetwork(n.ID))
	if len(names(t, d, "replaced")) != 1 {
		t.Fatal("cascade")
	}
	integrity(t, d)
	check(t, d.Reset())
	if len(names(t, d, "replaced")) != 0 {
		t.Fatal("reset")
	}
	integrity(t, d)
}

func TestSearchIndexBackfill(t *testing.T) {
	c := conf(t)
	old, err := sql.Open("sqlite", filepath.Join(c.ConfigDir, "webircchat.db"))
	check(t, err)
	_, err = old.Exec(schema + `INSERT INTO networks(id,name,host,port,tls,rejectUnauthorized,nick,altNick,username,realname,password,saslUsername,saslPassword,autoJoin,performCommands,autoConnect,createdAt)
 VALUES('n','n','h',1,0,0,'n','','u','r','','','','[]','[]',0,0);
 INSERT INTO channel_packs VALUES(7,'n','#a','bot',2.0,'existing.zip',NULL,NULL,1.0)`)
	check(t, err)
	check(t, old.Close())
	for range 2 {
		d := open(t, c)
		if got := names(t, d, "existing bot"); len(got) != 1 {
			t.Fatal(got)
		}
		integrity(t, d)
		check(t, d.Close())
	}
}

func BenchmarkSearch(b *testing.B) {
	c := conf(b)
	d := open(b, c)
	n := network(b, d)
	const total = 100_000
	files := make([]string, total)
	for i := range files {
		files[i] = fmt.Sprintf("Series.%d.S%02dE%02d.1080p.WEB.x264-GRP%d.mkv", i/100, i%10, i%24, i%7)
	}
	for start := 0; start < total; start += 1000 {
		addPacks(b, d, n.ID, "#packs", "Bot", start+1, files[start:start+1000]...)
	}
	for _, q := range []string{"series.777 s03", "1080p mkv", "absentterm", "s0 e1", "zq", ""} {
		b.Run(q, func(b *testing.B) {
			for b.Loop() {
				if _, err := d.Search(q); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func TestNukedRelease(t *testing.T) {
	d := open(t, conf(t))
	n := network(t, d)
	const rel = "Thieves.Highway.2025.2160p.HDR.WEB.H265-MEE"
	addPacks(t, d, n.ID, "#ELITEWAREZ", "Bot", 1, rel, rel+".mkv", rel+".tar", rel+"2.mkv")
	addPacks(t, d, n.ID, "#Other", "Bot", 5, rel+".mkv")
	if got := names(t, d, "Thieves"); len(got) != 5 {
		t.Fatal(got)
	}
	_, err := d.Message(models.Message{NetworkID: n.ID, Target: "#elitewarez", Type: "privmsg", Text: strings.ToLower(rel) + " has been NUKED! [mislabeled.HDR.2160p_rule.19.4]"})
	check(t, err)
	var count int
	check(t, d.sql.QueryRow("SELECT count(*) FROM channel_packs WHERE channel='#ELITEWAREZ'").Scan(&count))
	if count != 1 {
		t.Fatal(count)
	}
	if got := names(t, d, "Thieves"); !slices.Equal(got, []string{rel + ".mkv", rel + "2.mkv"}) {
		t.Fatal(got)
	}
	integrity(t, d)
}

func TestNukeBatchOrder(t *testing.T) {
	d := open(t, conf(t))
	n := network(t, d)
	pack := func(num int, name string) models.Message {
		return models.Message{NetworkID: n.ID, Target: "&test", DetectedPacks: []models.Pack{{Bot: "Bot", PackNumber: num, Filename: name}}}
	}
	_, err := d.SaveMessagesBatch([]models.Message{
		pack(1, "Some_Release.part1.rar"), pack(2, "SomeXRelease.tar"),
		{NetworkID: n.ID, Target: "&test", Type: "notice", Text: "[NUKE] Some_Release reason"},
		pack(3, "Some_Release.mkv"),
	})
	check(t, err)
	if got := names(t, d, "Release"); !slices.Equal(got, []string{"SomeXRelease.tar", "Some_Release.mkv"}) {
		t.Fatal(got)
	}
	integrity(t, d)
}

func TestSearchFiltered(t *testing.T) {
	t.Parallel()
	d := open(t, conf(t))
	n := network(t, d)
	addPacks(t, d, n.ID, "#zombie-warez", "ZombieOne", 1, "old.one.zip", "old.two.zip")
	addPacks(t, d, n.ID, "#zombie-warez", "ZombieTwo", 3, "old.three.zip")
	busy := make([]string, 501)
	for i := range busy {
		busy[i] = fmt.Sprintf("new.%d.zip", i)
	}
	addPacks(t, d, n.ID, "#THE.SOURCE", "Source", 100, busy...)
	for _, c := range []struct {
		opts SearchOptions
		want int
	}{
		{SearchOptions{}, 500},
		{SearchOptions{Channel: "#zombie-warez"}, 3},
		{SearchOptions{Channel: "#ZOMBIE-WAREZ"}, 0},
		{SearchOptions{Bot: "zombieone"}, 2},
		{SearchOptions{Query: "old", Channel: "#zombie-warez", Bot: "ZombieTwo"}, 1},
		{SearchOptions{Query: "new", Channel: "#zombie-warez"}, 0},
		{SearchOptions{Query: "ol", Channel: "#zombie-warez"}, 3},
	} {
		got, err := d.SearchFiltered(t.Context(), c.opts)
		check(t, err)
		if len(got) != c.want {
			t.Errorf("%+v: got %d, want %d", c.opts, len(got), c.want)
		}
	}
	facets, err := d.PackFacets(context.Background())
	check(t, err)
	if len(facets) != 3 {
		t.Fatal(facets)
	}
}

func TestFacetsMatchDistinct(t *testing.T) {
	d := open(t, conf(t))
	if got, err := d.PackFacets(context.Background()); err != nil || len(got) != 0 {
		t.Fatal(got, err)
	}
	for range 3 {
		n := network(t, d)
		for i := range 60 {
			addPacks(t, d, n.ID, []string{"#a", "#A", "#b", "Bot"}[rand.IntN(4)], []string{"Bot", "bot2", "BOT3", "[x]"}[rand.IntN(4)], i+1, "file.zip")
		}
	}
	want, err := list(d.sql, func(r scanner) (f PackFacet, err error) {
		err = r.Scan(&f.NetworkID, &f.Channel, &f.Bot, &f.Packs)
		return f, err
	},
		"SELECT networkId,channel,bot,COUNT(*) FROM channel_packs GROUP BY channel,networkId,bot ORDER BY channel,networkId,bot")
	check(t, err)
	got, err := d.PackFacets(context.Background())
	check(t, err)
	if !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestSearchDoesNotNeedTheWriter(t *testing.T) {
	d := open(t, conf(t))
	n := network(t, d)
	addPacks(t, d, n.ID, "#a", "Bot", 1, "file.zip")
	tx, err := d.sql.Begin() // Chat uses the only write connection.
	check(t, err)
	defer tx.Rollback()
	_, err = tx.Exec("DELETE FROM channel_packs")
	check(t, err)
	done := make(chan string, 1)
	go func() {
		found, err := d.Search("file")
		facets, err2 := d.PackFacets(context.Background())
		count, err3 := d.PackCount()
		done <- fmt.Sprint(len(found), len(facets), count, err, err2, err3)
	}()
	select {
	case got := <-done:
		if got != "1 1 1 <nil> <nil> <nil>" {
			t.Fatal(got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("search waits for the writer")
	}
	for _, pool := range []*sql.DB{d.reader, d.searcher} {
		if _, err = pool.Exec("DELETE FROM channel_packs"); err == nil {
			t.Fatal("reader can write")
		}
	}
}

// Without these seeks, every search reads the whole index or table.
func TestSearchPlans(t *testing.T) {
	d := open(t, conf(t))
	for query, want := range map[string][]string{
		"SELECT id FROM channel_packs p WHERE p.bot = 'Bot' ORDER BY p.updatedAt DESC LIMIT 500":                                                                                                        {"channel_packs_bot_updated (bot=?)"},
		"SELECT p.id FROM channel_packs p WHERE +p.id IN (SELECT rowid FROM pack_search WHERE pack_search MATCH 'abc') AND p.filename LIKE 'x' ORDER BY p.updatedAt DESC LIMIT 500":                     {"SCAN p USING INDEX channel_packs_updated"},
		"SELECT p.id FROM channel_packs p WHERE +p.id IN (SELECT rowid FROM pack_search WHERE pack_search MATCH 'abc') AND p.channel='#a' AND p.networkId IN ('n') ORDER BY p.updatedAt DESC LIMIT 500": {"channel_packs_channel_updated (channel=?)"},
		"SELECT p.id FROM channel_packs p WHERE p.updatedAt >= (SELECT updatedAt FROM channel_packs ORDER BY updatedAt DESC LIMIT 1 OFFSET 9) ORDER BY p.updatedAt DESC LIMIT 500":                      {"channel_packs_updated (updatedAt>?)", "COVERING INDEX channel_packs_updated"},
		deleteNukedPacks: {"SEARCH channel_packs USING INTEGER PRIMARY KEY (rowid=?)", "SEARCH pack_facets USING PRIMARY KEY (networkId=?)"},
		pruneBotPacks:    {"channel_packs_facets (channel=? AND networkId=? AND bot=?)"},
	} {
		plan, err := list(d.searcher, func(r scanner) (step string, err error) {
			var skip int
			err = r.Scan(&skip, &skip, &skip, &step)
			return step, err
		}, "EXPLAIN QUERY PLAN "+query, make([]any, strings.Count(query, "?"))...)
		check(t, err)
		for _, seek := range want {
			if !strings.Contains(strings.Join(plan, "\n"), seek) || strings.Contains(strings.Join(plan, "\n"), "TEMP B-TREE") {
				t.Errorf("%s:\n%s", seek, strings.Join(plan, "\n"))
			}
		}
	}
}

// Packs of offline bots stay in the database for a while. They must not push
// visible ones out of the result limit.
func TestHiddenPacksDoNotCount(t *testing.T) {
	t.Parallel()
	d := open(t, conf(t))
	n := network(t, d)
	files := make([]string, maxResults+100)
	for i := range files {
		files[i] = fmt.Sprintf("show.%d.zip", i)
	}
	addPacks(t, d, n.ID, "#a", "Online", 1, files[:20]...)
	addPacks(t, d, n.ID, "#a", "Offline", 1000, files...)
	hidden := []PackFacet{{NetworkID: n.ID, Channel: "#a", Bot: "OFFLINE"}}
	for _, q := range []string{"", "show", "sh", "show zip", "!absent"} {
		got, err := d.SearchFiltered(t.Context(), SearchOptions{Query: q, Hidden: hidden})
		check(t, err)
		if len(got) != 20 || got[0].Bot != "Online" || got[0].PackNumber != 20 {
			t.Fatalf("%q: %d", q, len(got))
		}
	}
}

func TestSearchStopsWhenCanceled(t *testing.T) {
	d := open(t, conf(t))
	n := network(t, d)
	addPacks(t, d, n.ID, "#a", "Bot", 1, "file.zip")
	// All connections busy: a canceled search must give up its place in the queue.
	for range 4 {
		conn, err := d.searcher.Conn(t.Context())
		check(t, err)
		defer conn.Close()
	}
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if _, err := d.SearchFiltered(ctx, SearchOptions{Query: "file"}); err != context.DeadlineExceeded {
		t.Fatal(err)
	}
}

// An endless query shows that the driver interrupts SQLite itself.
func TestQueriesAreInterrupted(t *testing.T) {
	d := open(t, conf(t))
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := listContext(ctx, d.searcher, func(r scanner) (n int, err error) { return n, r.Scan(&n) },
		"WITH RECURSIVE c(n) AS (SELECT 1 UNION ALL SELECT n+1 FROM c) SELECT count(*) FROM c")
	if err == nil || time.Since(start) > 2*time.Second {
		t.Fatal(err, time.Since(start))
	}
	if _, err = d.Search("file"); err != nil {
		t.Fatal(err)
	}
}
