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

	"webircchat/internal/models"
)

// sameFacets compares the summary with the packs, ignoring how bots are spelled.
func sameFacets(t *testing.T, d *DB) {
	t.Helper()
	got, err := d.PackFacets(context.Background())
	check(t, err)
	want, err := list(d.sql, func(r scanner) (f PackFacet, err error) {
		err = r.Scan(&f.NetworkID, &f.Channel, &f.Bot, &f.Packs)
		return f, err
	}, "SELECT networkId,channel,lower(bot),COUNT(*) FROM channel_packs GROUP BY 2,1,3 ORDER BY 2,1,3")
	check(t, err)
	for i := range got {
		got[i].Bot = strings.ToLower(got[i].Bot)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func TestFacetsFollowEveryChange(t *testing.T) {
	t.Parallel()
	d := open(t, conf(t))
	ids := []string{network(t, d).ID, network(t, d).ID, network(t, d).ID}
	channels, bots := []string{"#a", "#A", "#b"}, []string{"Bot", "bot", "[x]", "Two"}
	pick := func(from []string) string { return from[rand.IntN(len(from))] }
	for i := range 400 {
		id := pick(ids)
		switch rand.IntN(12) {
		case 0:
			_, err := d.DropPacks(PackFacet{NetworkID: id, Channel: pick(channels), Bot: pick(bots)}, []string{"", "#b"}[i%2], 1+rand.IntN(3))
			check(t, err)
		case 1:
			_, err := d.PruneBotPacks(id, pick(bots), pick([]string{"", "#a"}), 1+rand.IntN(3))
			check(t, err)
		case 2:
			_, err := d.Message(models.Message{NetworkID: id, Target: pick(channels), Type: "privmsg", Text: fmt.Sprintf("Release.Name-%d has been NUKED!", rand.IntN(5))})
			check(t, err)
		default:
			// Repeats, renames, moves between channels and new packs.
			addPacks(t, d, id, pick(channels), pick(bots), rand.IntN(12), fmt.Sprintf("Release.Name-%d.mkv", rand.IntN(5)), "other.zip")
		}
		sameFacets(t, d)
	}
	check(t, d.DeleteNetwork(ids[0]))
	sameFacets(t, d)
	// A batch that fails leaves the summary as it was.
	_, err := d.SaveMessagesBatch([]models.Message{{NetworkID: ids[1], Target: "#new", DetectedPacks: []models.Pack{{Bot: "B", PackNumber: 1, Filename: "x.zip"}}}, {NetworkID: "gone", Target: "#new"}})
	if err == nil {
		t.Fatal("saved a message of an unknown network")
	}
	sameFacets(t, d)
	integrity(t, d)
	check(t, d.Reset())
	if facets, err := d.PackFacets(t.Context()); err != nil || len(facets) != 0 {
		t.Fatal(facets, err)
	}
}

// v1.2.17 had no pack_facets.
func TestFacetsUpgrade(t *testing.T) {
	c := conf(t)
	d := open(t, c)
	n := network(t, d)
	addPacks(t, d, n.ID, "#a", "Bot", 1, "one.zip", "two.zip")
	addPacks(t, d, n.ID, "#b", "bot", 5, "three.zip")
	check(t, d.Close())
	old, err := sql.Open("sqlite", filepath.Join(c.ConfigDir, "webircchat.db"))
	check(t, err)
	_, err = old.Exec("DROP TRIGGER pack_facets_insert; DROP TRIGGER pack_facets_update; DROP TRIGGER pack_facets_delete; DROP TABLE pack_facets")
	check(t, err)
	check(t, old.Close())
	for i := range 2 {
		d = open(t, c)
		sameFacets(t, d)
		addPacks(t, d, n.ID, "#a", "Bot", 10+i, "new.zip")
		sameFacets(t, d)
		if count, err := d.PackCount(); err != nil || count != 4+i {
			t.Fatal(count, err)
		}
		check(t, d.Close())
	}
}
