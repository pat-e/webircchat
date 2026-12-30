package irc

import (
	"cmp"
	"slices"
	"strings"

	"webircchat/internal/db"
	"webircchat/internal/models"
)

type unreadRow struct {
	seq, at int64
	// id is 0 until the message is saved.
	id                          int64
	announce, filtered, mention bool
}

// unreadRows tracks which messages the counters of a buffer stand for, so that
// they can drop those that are deleted before they are read.
type unreadRows struct {
	rows []unreadRow // ordered by seq
	// The highest pruned IDs. A message can be pruned before its ID is known here.
	chat, noise int64
}

func (u *unreadRows) pruned(r unreadRow) bool {
	last := u.chat
	if r.announce || r.filtered {
		last = u.noise
	}
	return r.id != 0 && r.id <= last
}

func (n *network) addUnread(b *models.BufferState, m models.Message) {
	key := strings.ToLower(b.Target)
	u := n.unread[key]
	if u == nil {
		u = &unreadRows{}
		n.unread[key] = u
	}
	r := unreadRow{seq: m.UnreadSeq, at: m.Timestamp, announce: m.IsAnnounce, filtered: m.IsFiltered, mention: m.IsMention}
	u.rows = append(u.rows, r)
	countRow(b, r)
}

func countRow(b *models.BufferState, r unreadRow) {
	b.Unread++
	switch {
	case r.announce:
		b.AnnounceUnread++
		if r.filtered {
			b.FilteredAnnounceUnread++
		}
	case r.filtered:
		b.FilteredUnread++
	}
	if r.mention {
		b.Mentions++
	}
}

func clearUnread(b *models.BufferState) {
	b.Unread, b.AnnounceUnread, b.FilteredUnread, b.FilteredAnnounceUnread, b.Mentions = 0, 0, 0, 0, 0
}

// savedUnread records the ID of a message, unless it was read meanwhile.
func (n *network) savedUnread(m models.Message) {
	u := n.unread[strings.ToLower(m.Target)]
	if u == nil {
		return
	}
	i, found := slices.BinarySearchFunc(u.rows, m.UnreadSeq, func(r unreadRow, seq int64) int { return cmp.Compare(r.seq, seq) })
	if !found {
		return
	}
	u.rows[i].id = m.ID
	if u.pruned(u.rows[i]) {
		n.filterUnread(m.Target, func(r unreadRow) bool { return r.seq == m.UnreadSeq })
	}
}

// filterUnread drops matching rows and reports whether the counters changed.
func (n *network) filterUnread(target string, drop func(unreadRow) bool) bool {
	u, b := n.unread[strings.ToLower(target)], n.find(target)
	if u == nil || b == nil {
		return false
	}
	old := len(u.rows)
	u.rows = slices.DeleteFunc(u.rows, drop)
	n.countUnread(b)
	return len(u.rows) != old
}

// countUnread sets the counters of a buffer that has an entry in n.unread.
func (n *network) countUnread(b *models.BufferState) {
	clearUnread(b)
	for _, r := range n.unread[strings.ToLower(b.Target)].rows {
		countRow(b, r)
	}
}

// pruned implements db.OnPrune. The batch that caused the pruning broadcasts
// the new counters.
func (s *Store) pruned(p db.Pruned) error {
	if err := s.archive(p.NetworkID, p.Target, p.Messages); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	n := s.networks[p.NetworkID]
	if n == nil {
		return nil
	}
	if u := n.unread[strings.ToLower(p.Target)]; u != nil {
		if p.Noise {
			u.noise = p.LastID
		} else {
			u.chat = p.LastID
		}
		n.filterUnread(p.Target, u.pruned)
	}
	return nil
}

// dropUnread forgets unread messages that the retention setting deleted.
func (s *Store) dropUnread(id, target string, cutoff int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if n := s.networks[id]; n != nil && n.filterUnread(target, func(r unreadRow) bool { return r.id != 0 && r.at < cutoff }) {
		s.publish(id, *n.find(target))
	}
}
