package packs

import (
	"cmp"
	"context"
	"slices"
	"strings"

	"webircchat/internal/models"
)

const (
	MaxResults = 500
	maxTerms   = 20
	// checkEvery is how many packs a search reads before it looks for a cancel.
	checkEvery = 4096
)

// SearchOptions narrows a search. Empty fields match everything.
type SearchOptions struct {
	Query, Channel, Bot string
	// Channels replaces Channel with several, such as the spellings of one name.
	Channels []ChannelRef
	// Hidden packs, such as those of bots that are offline, do not use up the
	// result limit.
	Hidden []Facet
	// Oldest returns the oldest packs instead of the newest.
	Oldest bool
}

type ChannelRef struct {
	NetworkID string `json:"networkId"`
	Channel   string `json:"channel"`
}

// parse splits a query into words that a pack must contain and words that it
// must not contain. The latter start with "!". A lone "!" is plain text.
func parse(query string) (include, exclude []string) {
	seen := map[string]bool{}
	for _, term := range strings.Fields(query) {
		if term = Fold(term); seen[term] {
			continue
		}
		seen[term] = true
		if word, excluded := strings.CutPrefix(term, "!"); excluded && word != "" {
			exclude = append(exclude, word)
		} else {
			include = append(include, term)
		}
		if len(seen) == maxTerms {
			break
		}
	}
	// Longer words are rarer, so they rule out a pack sooner.
	slices.SortStableFunc(include, func(a, b string) int { return cmp.Compare(len(b), len(a)) })
	return include, exclude
}

// skip marks groups whose packs cannot match. Lower bits stand for the words
// that the filename still has to contain.
const skip = 1 << 31

// needs decides for each group what is left to check in the filename. Most of
// the filters and all matches in channels and bots are settled here.
func (x *Index) needs(opts SearchOptions, include, exclude []string) []uint32 {
	bot := Fold(opts.Bot)
	refs := map[ChannelRef]bool{}
	for _, c := range opts.Channels {
		refs[c] = true
	}
	hidden := map[groupKey]bool{}
	for _, f := range opts.Hidden {
		hidden[groupKey{f.NetworkID, f.Channel, Fold(f.Bot)}] = true
	}
	needs := make([]uint32, len(x.groups))
	for i, g := range x.groups {
		name, channel := Fold(g.bot), Fold(g.channel)
		contains := func(word string) bool { return strings.Contains(name, word) || strings.Contains(channel, word) }
		selected := g.n > 0 && (bot == "" || name == bot) && !hidden[groupKey{g.network, g.channel, name}]
		if len(refs) > 0 {
			selected = selected && refs[ChannelRef{g.network, g.channel}]
		} else {
			selected = selected && (opts.Channel == "" || g.channel == opts.Channel)
		}
		if !selected || slices.ContainsFunc(exclude, contains) {
			needs[i] = skip
			continue
		}
		for j, word := range include {
			if !contains(word) {
				needs[i] |= 1 << j
			}
		}
	}
	return needs
}

func matches(name string, need uint32, include, exclude []string) bool {
	for i := 0; need != 0; i, need = i+1, need>>1 {
		if need&1 != 0 && !strings.Contains(name, include[i]) {
			return false
		}
	}
	for _, word := range exclude {
		if strings.Contains(name, word) {
			return false
		}
	}
	return true
}

// newest orders packs by time, and packs of the same time by bot and number.
func (x *Index) newest(a, b uint32) int {
	p, q := &x.packs[a], &x.packs[b]
	return cmp.Or(cmp.Compare(q.updatedAt, p.updatedAt), cmp.Compare(p.group, q.group), cmp.Compare(p.number, q.number))
}

// oldest is like newest with the time reversed. Packs without a time still come
// last, because their age is unknown.
func (x *Index) oldest(a, b uint32) int {
	p, q := &x.packs[a], &x.packs[b]
	if p.updatedAt == q.updatedAt || p.updatedAt == 0 || q.updatedAt == 0 {
		return x.newest(a, b)
	}
	return cmp.Compare(p.updatedAt, q.updatedAt)
}

// Search returns the newest or oldest packs whose filename, bot or channel contains every
// term, ignoring ASCII case. A term starting with "!" instead excludes packs that
// contain the rest of it. Channel matches exactly and Bot ignores case. Results
// have no Host. The search stops when ctx ends.
func (x *Index) Search(ctx context.Context, opts SearchOptions) ([]models.SearchResult, error) {
	include, exclude := parse(opts.Query)
	x.mu.RLock()
	defer x.mu.RUnlock()
	needs := x.needs(opts, include, exclude)
	found := selection{limit: MaxResults, compare: x.newest}
	// Most new packs are at the end, and most old ones at the start. The sooner
	// the results are full, the fewer filenames are read.
	slot, step := len(x.packs)-1, -1
	if opts.Oldest {
		found.compare, slot, step = x.oldest, 0, 1
	}
	for ; slot >= 0 && slot < len(x.packs); slot += step {
		if slot%checkEvery == 0 && ctx.Err() != nil {
			return nil, ctx.Err()
		}
		p := &x.packs[slot]
		if need := needs[p.group]; need != skip && found.wants(uint32(slot)) && matches(p.folded(), need, include, exclude) {
			found.add(uint32(slot))
		}
	}
	slots := found.sorted()
	results := make([]models.SearchResult, len(slots))
	for i, slot := range slots {
		p := &x.packs[slot]
		g := &x.groups[p.group]
		results[i] = models.SearchResult{Source: "local", NetworkID: g.network, Channel: g.channel, Bot: g.bot, PackNumber: p.number, Filename: p.name(), UpdatedAt: p.updatedAt}
		if size := p.size.Value(); size != "" {
			results[i].Size, results[i].SizeBytes = &size, sizeBytes(size)
		}
	}
	return results, ctx.Err()
}

// selection keeps the first limit slots in the order of compare. It sorts only
// when twice as many have gathered.
type selection struct {
	limit   int
	compare func(a, b uint32) int
	slots   []uint32
	full    bool
	last    uint32 // the last slot that is still in, once full
}

// wants reports whether a slot would be among the first ones so far.
func (s *selection) wants(slot uint32) bool { return !s.full || s.compare(slot, s.last) < 0 }

func (s *selection) add(slot uint32) {
	if !s.wants(slot) {
		return
	}
	if s.slots = append(s.slots, slot); len(s.slots) >= 2*s.limit {
		s.sorted()
		s.full, s.last = true, s.slots[s.limit-1]
	}
}

func (s *selection) sorted() []uint32 {
	slices.SortFunc(s.slots, s.compare)
	s.slots = s.slots[:min(len(s.slots), s.limit)]
	return s.slots
}
