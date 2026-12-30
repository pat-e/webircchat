package db

import (
	"slices"
	"sync"

	"webircchat/internal/models"
	"webircchat/internal/packs"
)

// maxNoise is the limit of each buffer for XDCC announces, custom-filtered
// messages and channel events together.
const maxNoise = 200

// isNoise reports whether a message stays in memory instead of the database.
func isNoise(m models.Message) bool { return m.IsAnnounce || m.IsFiltered || m.IsChannelEvent() }

// ring holds the latest messages of one buffer. Until it is full, the oldest
// one is the first.
type ring struct {
	rows   []models.Message
	oldest int
}

func (r *ring) all() []models.Message { return slices.Concat(r.rows[r.oldest:], r.rows[:r.oldest]) }

// noise keeps the latest announces, custom-filtered messages and channel events
// of every buffer. They
// come all the time, and nobody needs them after a restart, so they must not
// cost any disk writes.
type noise struct {
	mu    sync.RWMutex
	limit int
	// buffers has an entry for every saved network, so that late messages of a
	// deleted one are rejected without a query.
	buffers map[string]map[string]*ring
}

func newNoise(limit int, networks []string) *noise {
	n := &noise{limit: limit, buffers: map[string]map[string]*ring{}}
	for _, id := range networks {
		n.addNetwork(id)
	}
	return n
}

func (n *noise) addNetwork(id string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.buffers[id] == nil {
		n.buffers[id] = map[string]*ring{}
	}
}

func (n *noise) removeNetwork(id string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	delete(n.buffers, id)
}

func (n *noise) reset() {
	n.mu.Lock()
	defer n.mu.Unlock()
	clear(n.buffers)
}

func (n *noise) hasNetwork(id string) bool {
	n.mu.RLock()
	defer n.mu.RUnlock()
	return n.buffers[id] != nil
}

// add stores the noise in batch and returns the last ID that each full buffer
// dropped.
func (n *noise) add(batch []models.Message) map[Buffer]int64 {
	n.mu.Lock()
	defer n.mu.Unlock()
	dropped := map[Buffer]int64{}
	for _, m := range batch {
		if !isNoise(m) {
			continue
		}
		// These are only for the first delivery.
		m.RawText, m.UnreadSeq, m.Silent = "", 0, false
		b := Buffer{m.NetworkID, packs.Fold(m.Target)}
		r := n.buffers[b.NetworkID][b.Target]
		if r == nil {
			r = &ring{}
			n.buffers[b.NetworkID][b.Target] = r
		}
		if len(r.rows) < n.limit {
			r.rows = append(r.rows, m)
			continue
		}
		dropped[b] = r.rows[r.oldest].ID
		r.rows[r.oldest] = m
		r.oldest = (r.oldest + 1) % n.limit
	}
	return dropped
}

// list returns the matching messages of a buffer, oldest first.
func (n *noise) list(id, target string, match func(models.Message) bool) []models.Message {
	n.mu.RLock()
	defer n.mu.RUnlock()
	r := n.buffers[id][packs.Fold(target)]
	if r == nil {
		return nil
	}
	return slices.DeleteFunc(r.all(), func(m models.Message) bool { return !match(m) })
}

// buffersBefore lists the buffers that have messages older than cutoffMs.
func (n *noise) buffersBefore(cutoffMs int64) []Buffer {
	n.mu.RLock()
	defer n.mu.RUnlock()
	var found []Buffer
	for id, buffers := range n.buffers {
		for _, r := range buffers {
			if slices.ContainsFunc(r.rows, func(m models.Message) bool { return m.Timestamp < cutoffMs }) {
				found = append(found, Buffer{id, r.rows[0].Target})
			}
		}
	}
	return found
}

// remove deletes the matching messages of a buffer.
func (n *noise) remove(id, target string, match func(models.Message) bool) {
	n.mu.Lock()
	defer n.mu.Unlock()
	key := packs.Fold(target)
	r := n.buffers[id][key]
	if r == nil {
		return
	}
	if rows := slices.DeleteFunc(r.all(), match); len(rows) > 0 {
		*r = ring{rows: rows}
	} else {
		delete(n.buffers[id], key)
	}
}
