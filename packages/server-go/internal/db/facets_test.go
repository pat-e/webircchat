package db

import (
	"cmp"
	"context"
	"fmt"
	"math/rand/v2"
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
	found, err := d.Search("")
	check(t, err)
	counts := map[PackFacet]int{}
	for _, p := range found {
		counts[PackFacet{NetworkID: p.NetworkID, Channel: p.Channel, Bot: strings.ToLower(p.Bot)}]++
	}
	want := []PackFacet{}
	for f, n := range counts {
		f.Packs = n
		want = append(want, f)
	}
	slices.SortFunc(want, func(a, b PackFacet) int {
		return cmp.Or(cmp.Compare(a.Channel, b.Channel), cmp.Compare(a.NetworkID, b.NetworkID), cmp.Compare(a.Bot, b.Bot))
	})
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
	check(t, d.Reset())
	if facets, err := d.PackFacets(t.Context()); err != nil || len(facets) != 0 {
		t.Fatal(facets, err)
	}
}
