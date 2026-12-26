package db

import (
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"webircchat/internal/models"
)

func rows(t testing.TB, d *DB, table string) int {
	t.Helper()
	var n int
	if err := d.sql.QueryRow("SELECT COUNT(*) FROM " + table).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func packCount(t testing.TB, d *DB) int {
	t.Helper()
	n, err := d.PackCount()
	check(t, err)
	return n
}

func TestBatchIsAtomic(t *testing.T) {
	d := open(t, conf(t))
	n := network(t, d)
	good := models.Message{NetworkID: n.ID, Target: "#a", DetectedPacks: []models.Pack{{Bot: "b", PackNumber: 1, Filename: "file"}}}
	if _, err := d.SaveMessagesBatch([]models.Message{good, {NetworkID: "unknown"}}); err == nil {
		t.Fatal("saved a message for an unknown network")
	}
	if rows(t, d, "messages") != 0 || packCount(t, d) != 0 {
		t.Fatal("partial batch")
	}
	input := []models.Message{good, good}
	saved, err := d.SaveMessagesBatch(input)
	check(t, err)
	if saved[0].ID == 0 || saved[1].ID <= saved[0].ID || input[0].ID != 0 || packCount(t, d) != 1 {
		t.Fatal(saved)
	}
	saved, err = d.SaveMessagesBatch(nil)
	check(t, err)
	if len(saved) != 0 {
		t.Fatal(saved)
	}
}

func TestBatchPruning(t *testing.T) {
	c := conf(t)
	c.History = 100
	d := open(t, c)
	n := network(t, d)
	add := func(target string, count, want int) {
		t.Helper()
		batch := make([]models.Message, count)
		for i := range batch {
			batch[i] = models.Message{NetworkID: n.ID, Target: target}
		}
		_, err := d.SaveMessagesBatch(batch)
		check(t, err)
		history, err := d.History(n.ID, target, 1<<50, 500)
		check(t, err)
		if len(history) != want {
			t.Fatalf("%s: got %d, want %d", target, len(history), want)
		}
	}
	add("#A", 150, 100)
	add("#a", 40, 140)
	add("#b", 30, 30)
	add("#a", 10, 100)
}

func TestBatcherSizeIntervalAndClose(t *testing.T) {
	d := open(t, conf(t))
	n := network(t, d)
	batches := make(chan []models.Message, 10)
	b := d.NewMessageBatcher(func(m []models.Message) { batches <- m })
	m := models.Message{NetworkID: n.ID, Target: "#a"}
	for range BatchSize - 1 {
		check(t, b.Add(m))
	}
	check(t, b.Add(m))
	select {
	case got := <-batches:
		if len(got) != BatchSize || got[0].ID == 0 {
			t.Fatal(len(got))
		}
	default:
		t.Fatal("a full batch must be saved before Add returns")
	}
	check(t, b.Add(m))
	select {
	case got := <-batches:
		if len(got) != 1 {
			t.Fatal(len(got))
		}
	case <-time.After(10 * time.Second):
		t.Fatal("interval did not flush")
	}
	check(t, b.Add(m))
	check(t, b.Flush())
	check(t, b.Flush())
	check(t, b.Add(m))
	check(t, b.Close())
	check(t, b.Close())
	if err := b.Add(m); !errors.Is(err, ErrBatcherClosed) {
		t.Fatal(err)
	}
	if got := rows(t, d, "messages"); got != BatchSize+3 {
		t.Fatal(got)
	}
	if len(batches) != 2 {
		t.Fatal("empty flush reported a batch")
	}
}

func TestBatcherKeepsGoodMessages(t *testing.T) {
	d := open(t, conf(t))
	n := network(t, d)
	var saved []models.Message
	b := d.NewMessageBatcher(func(m []models.Message) { saved = append(saved, m...) })
	for _, id := range []string{n.ID, "deleted", n.ID} {
		check(t, b.Add(models.Message{NetworkID: id, Target: "#a", Text: id}))
	}
	if b.Flush() == nil {
		t.Fatal("missing error")
	}
	if len(saved) != 2 || saved[0].ID == 0 || rows(t, d, "messages") != 2 {
		t.Fatal(saved)
	}
	check(t, b.Close())
}

func TestBatcherConcurrency(t *testing.T) {
	d := open(t, conf(t))
	n := network(t, d)
	var saved []models.Message // guarded by the batcher's serialized callbacks
	b := d.NewMessageBatcher(func(m []models.Message) { saved = append(saved, m...) })
	const writers, each = 4, 120
	var wg sync.WaitGroup
	for w := range writers {
		wg.Go(func() {
			target := fmt.Sprintf("#%d", w)
			for i := range each {
				err := b.Add(models.Message{NetworkID: n.ID, Target: target, Timestamp: int64(i),
					DetectedPacks: []models.Pack{{Bot: target, PackNumber: i%50 + 1, Filename: fmt.Sprintf("file%d.zip", i)}}})
				if err != nil {
					t.Error(err)
				}
			}
		})
	}
	for range 2 {
		wg.Go(func() {
			for range 10 {
				if err := b.Flush(); err != nil {
					t.Error(err)
				}
				if _, err := d.Search("file1 zip"); err != nil {
					t.Error(err)
				}
				d.Settings()
			}
		})
	}
	wg.Wait()
	check(t, b.Close())
	if len(saved) != writers*each || rows(t, d, "messages") != writers*each || packCount(t, d) != writers*50 {
		t.Fatal(len(saved), rows(t, d, "messages"), packCount(t, d))
	}
	last := map[string]int64{}
	var id int64
	for _, m := range saved {
		if m.ID <= id || m.Timestamp != last[m.Target] {
			t.Fatalf("out of order: %+v", m)
		}
		id = m.ID
		last[m.Target]++
	}
}

func TestBatcherCloseRace(t *testing.T) {
	c := conf(t)
	c.History = 1 << 30 // Pruned messages would look like lost ones.
	d := open(t, c)
	n := network(t, d)
	b := d.NewMessageBatcher(nil)
	accepted := make(chan int, 4)
	for range 4 {
		go func() {
			count := 0
			for b.Add(models.Message{NetworkID: n.ID, Target: "#a"}) == nil {
				count++
			}
			accepted <- count
		}()
	}
	time.Sleep(20 * time.Millisecond)
	check(t, b.Close())
	total := 0
	for range 4 {
		total += <-accepted
	}
	if got := rows(t, d, "messages"); got != total {
		t.Fatalf("accepted %d, saved %d", total, got)
	}
}

func BenchmarkIngest(b *testing.B) {
	for _, size := range []int{1, BatchSize} {
		b.Run(fmt.Sprint(size), func(b *testing.B) {
			d := open(b, conf(b))
			n := network(b, d)
			batch := make([]models.Message, size)
			for i := 0; b.Loop(); i += size {
				for j := range batch {
					batch[j] = models.Message{NetworkID: n.ID, Target: "#a", Text: "announce",
						DetectedPacks: []models.Pack{{Bot: "Bot", PackNumber: (i+j)%5000 + 1, Filename: fmt.Sprintf("Series.%d.1080p.mkv", (i+j)%5000)}}}
				}
				if _, err := d.SaveMessagesBatch(batch); err != nil {
					b.Fatal(err)
				}
			}
			b.ReportMetric(float64(b.N*size)/b.Elapsed().Seconds(), "msg/s")
		})
	}
}
