package db

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"sync"
	"testing"

	"webircchat/internal/models"
)

func texts(t testing.TB, d *DB, id, target string) string {
	t.Helper()
	rows, err := d.History(id, target, 1<<50, 1<<20)
	check(t, err)
	got := ""
	for _, m := range rows {
		got += m.Text + "|"
	}
	return got
}

func TestNoiseStaysInMemory(t *testing.T) {
	t.Parallel()
	c := conf(t)
	d := open(t, c)
	id := network(t, d).ID
	var saved []models.Message
	b := d.NewMessageBatcher(func(m []models.Message) { saved = append(saved, m...) })
	add := func(kind, text string, announce bool) {
		t.Helper()
		check(t, b.Add(models.Message{NetworkID: id, Target: "#Chat", Type: kind, Text: text, IsAnnounce: announce, RawText: "secret", UnreadSeq: 7}))
	}
	for i, kind := range []string{"privmsg", "notice", "action", "system", "topic", "error"} {
		add(kind, fmt.Sprint("human", i), false)
		add([]string{"join", "part", "quit", "nick"}[i%4], fmt.Sprint("event", i), false)
		add("privmsg", fmt.Sprint("bot", i), true)
	}
	check(t, b.Flush())
	if got := rows(t, d, "messages"); got != 6 {
		t.Fatal(got)
	}
	want := ""
	for i := range 6 {
		want += fmt.Sprintf("human%[1]d|event%[1]d|bot%[1]d|", i)
	}
	if got := texts(t, d, id, "#chat"); got != want {
		t.Fatal(got)
	}
	for i, m := range saved {
		if m.RawText == "" || m.UnreadSeq == 0 || i > 0 && m.ID != saved[i-1].ID+1 {
			t.Fatal(i, m)
		}
	}
	history, err := d.History(id, "#CHAT", 1<<50, 100)
	check(t, err)
	for i, m := range history {
		if m.ID != saved[i].ID || m.RawText != "" || m.UnreadSeq != 0 || m.DetectedPacks == nil || m.IsAnnounce != saved[i].IsAnnounce {
			t.Fatal(i, m)
		}
	}
	check(t, b.Close())
	check(t, d.Close())
	// Later IDs are higher than those of the noise that is gone now.
	d = open(t, c)
	if got := texts(t, d, id, "#chat"); got != "human0|human1|human2|human3|human4|human5|" {
		t.Fatal(got)
	}
	for _, announce := range []bool{true, false} {
		m, err := d.Message(models.Message{NetworkID: id, Target: "#chat", IsAnnounce: announce})
		check(t, err)
		if m.ID <= saved[len(saved)-1].ID || m.ID >= 1<<50 {
			t.Fatal(m.ID)
		}
	}
}

// Pages of any size, with or without a filter, must show every message once
// while noise lies between, above and below the stored conversation.
func TestHistoryPagesAcrossNoise(t *testing.T) {
	t.Parallel()
	d := open(t, conf(t))
	id := network(t, d).ID
	var want []models.Message
	for i := range 800 {
		m := models.Message{NetworkID: id, Target: "#a", Type: "privmsg", Text: fmt.Sprint(i)}
		if i%7 == 0 || i > 700 && i < 750 {
			m.Type = "join"
		} else if i%3 == 0 {
			m.IsAnnounce = true
		}
		want = append(want, m)
	}
	for i := 0; i < len(want); {
		batch := want[i:min(len(want), i+1+rand.IntN(40))]
		saved, err := d.SaveMessagesBatch(batch)
		check(t, err)
		i += copy(batch, saved)
	}
	noise := 0
	for i := len(want) - 1; i >= 0; i-- {
		if isNoise(want[i]) {
			if noise++; noise > maxNoise {
				want = slices.Delete(want, i, i+1)
			}
		}
	}
	for name, visible := range map[string]func(models.Message) bool{
		"all": nil, "no announces": func(m models.Message) bool { return !m.IsAnnounce },
		"no events": func(m models.Message) bool { return !m.IsChannelEvent() }, "conversation": func(m models.Message) bool { return !isNoise(m) },
	} {
		expected := want
		if visible != nil {
			expected = slices.DeleteFunc(slices.Clone(want), func(m models.Message) bool { return !visible(m) })
		}
		for _, limit := range []int{7, 100, 500, 5000} {
			var got []models.Message
			before := int64(1 << 50)
			for {
				var page []models.Message
				var err error
				if visible == nil {
					page, err = d.History(id, "#a", before, limit)
				} else {
					page, err = d.FilteredHistory(id, "#a", before, limit, visible)
				}
				check(t, err)
				got = append(slices.Clone(page), got...)
				if len(page) < limit {
					break // The client stops here as well.
				}
				before = page[0].ID
			}
			if !slices.EqualFunc(got, expected, func(a, b models.Message) bool { return a.ID == b.ID && a.Text == b.Text }) {
				t.Fatalf("%s, %d per page: got %d messages, want %d", name, limit, len(got), len(expected))
			}
		}
	}
}

// A page must not have a gap below its last message, because clients only ask
// for older ones.
func TestHistoryIsCompleteWhileSaving(t *testing.T) {
	t.Parallel()
	d := open(t, conf(t))
	id := network(t, d).ID
	var wg sync.WaitGroup
	done := make(chan struct{})
	for range 3 {
		wg.Go(func() {
			for running := true; running; {
				select {
				case <-done:
					running = false
				default:
				}
				page, err := d.History(id, "#a", 1<<50, 20)
				if err != nil {
					t.Error(err)
				}
				for i := 1; i < len(page); i++ {
					if page[i].ID != page[i-1].ID+1 {
						t.Errorf("gap: %d, %d", page[i-1].ID, page[i].ID)
						return
					}
				}
			}
		})
	}
	for range 400 {
		batch := make([]models.Message, 1+rand.IntN(4))
		for i := range batch {
			batch[i] = models.Message{NetworkID: id, Target: "#a", Type: "privmsg", IsAnnounce: rand.IntN(2) == 0}
		}
		if _, err := d.SaveMessagesBatch(batch); err != nil {
			t.Error(err)
		}
	}
	close(done)
	wg.Wait()
}

func TestNoiseIsDeleted(t *testing.T) {
	d := open(t, conf(t))
	id, other := network(t, d).ID, network(t, d).ID
	fill := func() {
		t.Helper()
		for _, target := range []string{"#A", "#b"} {
			for _, network := range []string{id, other} {
				_, err := d.SaveMessagesBatch([]models.Message{
					{NetworkID: network, Target: target, Type: "privmsg", Text: "human", Timestamp: 10},
					{NetworkID: network, Target: target, Type: "join", Text: "event", Timestamp: 20},
					{NetworkID: network, Target: target, Type: "privmsg", Text: "bot", Timestamp: 30, IsAnnounce: true},
				})
				check(t, err)
			}
		}
	}
	expect := func(want ...string) {
		t.Helper()
		got := []string{texts(t, d, id, "#a"), texts(t, d, id, "#b"), texts(t, d, other, "#a"), texts(t, d, other, "#b")}
		if !slices.Equal(got, want) {
			t.Fatal(got)
		}
	}
	const all = "human|event|bot|"
	fill()
	expect(all, all, all, all)
	check(t, d.ClearMessages(id, "#a"))
	expect("", all, all, all)

	check(t, d.DeleteMessagesBefore(id, "#B", 30))
	expect("", "bot|", all, all)
	if buffers, err := d.BuffersBefore(31); err != nil || len(buffers) != 3 || !slices.Contains(buffers, Buffer{id, "#b"}) {
		t.Fatal(buffers, err)
	}
	if exported, err := d.MessagesBefore(other, "#a", 30); err != nil || len(exported) != 2 || exported[1].Text != "event" {
		t.Fatal(exported, err)
	}

	check(t, d.DeleteNetwork(other))
	expect("", "bot|", "", "")
	late := models.Message{NetworkID: other, Target: "#a", IsAnnounce: true, DetectedPacks: []models.Pack{{Bot: "b", PackNumber: 1, Filename: "late"}}}
	if _, err := d.Message(late); err == nil || packCount(t, d) != 0 || len(d.noise.buffers) != 1 {
		t.Fatal("saved an announce of a deleted network", err)
	}
	// One bad message must not keep the others of its batch in memory.
	if _, err := d.SaveMessagesBatch([]models.Message{{NetworkID: id, Target: "#a", Type: "join"}, {NetworkID: other, Target: "#a"}}); err == nil {
		t.Fatal("saved a message of a deleted network")
	}
	expect("", "bot|", "", "")

	check(t, d.Reset())
	expect("", "", "", "")
	id = network(t, d).ID
	_, err := d.Message(models.Message{NetworkID: id, Target: "#a", Type: "join", Text: "again"})
	check(t, err)
	expect("again|", "", "", "")
}

func TestNoiseLimit(t *testing.T) {
	for _, history := range []int{3, 2000} {
		c := conf(t)
		c.History = history
		d := open(t, c)
		id := network(t, d).ID
		var last int64
		d.OnPrune = func(p Pruned) error {
			if !p.Noise || p.Target != "#a" || p.LastID <= last || len(p.Messages) != 0 {
				t.Error(p)
			}
			last = p.LastID
			return errors.New("ignored")
		}
		limit := min(history, maxNoise)
		for i := range 50 {
			batch := make([]models.Message, 13)
			for j := range batch {
				batch[j] = models.Message{NetworkID: id, Target: "#A", IsAnnounce: true, Text: fmt.Sprint(i*13 + j)}
			}
			_, err := d.SaveMessagesBatch(batch)
			check(t, err)
		}
		kept, err := d.History(id, "#a", 1<<50, 1000)
		check(t, err)
		if len(kept) != limit || kept[0].Text != fmt.Sprint(650-limit) || kept[0].ID != last+1 || rows(t, d, "messages") != 0 {
			t.Fatal(len(kept), kept[0], last)
		}
		if !strings.HasSuffix(texts(t, d, id, "#a"), "|649|") {
			t.Fatal("wrong order")
		}
	}
}
