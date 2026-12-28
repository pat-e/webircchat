// Package packs keeps the index of announced XDCC packs in memory. It writes to
// disk only when it saves a snapshot of itself.
package packs

import (
	"cmp"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unique"

	"webircchat/internal/models"
)

// refreshAfter is how old updatedAt gets before a repeated announcement renews
// it. Bots announce the same packs all day. Without this, the newest results
// would be whatever was repeated last, and a snapshot would never be up to date.
const refreshAfter = 24 * time.Hour

// Index holds one pack for each network, bot (ignoring ASCII case) and number.
type Index struct {
	path string
	max  int

	mu    sync.RWMutex
	packs []pack
	// Packs refer to their network, channel and bot by a number in groups. Unused
	// numbers are in free.
	groups   []group
	free     []uint32
	groupIDs map[groupKey]uint32
	// bots maps the pack numbers of each bot to positions in packs.
	bots map[botKey]map[int]uint32
	// generation counts changes, so that an unchanged index is not saved again.
	generation uint64

	// saving serializes access to the file and guards saved, which is the
	// generation that the file holds. Always take it before mu.
	saving sync.Mutex
	saved  uint64
}

type pack struct {
	// text holds the filename twice, the second time folded for searches.
	text      string
	size      unique.Handle[string]
	updatedAt int64
	number    int
	group     uint32
}

func (p *pack) name() string   { return p.text[:len(p.text)/2] }
func (p *pack) folded() string { return p.text[len(p.text)/2:] }

func text(name string) string {
	var b strings.Builder
	b.Grow(2 * len(name))
	b.WriteString(name)
	b.WriteString(Fold(name))
	return b.String()
}

type groupKey struct{ network, channel, bot string }

type group struct {
	groupKey
	n     int
	slots map[int]uint32 // of the bot, shared by all its groups
}

type botKey struct{ network, bot string }

func newIndex(path string, limit int) *Index {
	return &Index{path: path, max: limit, groupIDs: map[groupKey]uint32{}, bots: map[botKey]map[int]uint32{}}
}

// Fold lowers ASCII letters only, like NOCASE and LIKE in SQLite.
func Fold(s string) string {
	for i := range len(s) {
		if 'A' <= s[i] && s[i] <= 'Z' {
			b := []byte(s)
			for ; i < len(b); i++ {
				if 'A' <= b[i] && b[i] <= 'Z' {
					b[i] += 'a' - 'A'
				}
			}
			return string(b)
		}
	}
	return s
}

var sizePattern = regexp.MustCompile(`(?i)^([\d.]+)\s*([KMGT]?)`)

func sizeBytes(s string) *int64 {
	m := sizePattern.FindStringSubmatch(s)
	if m == nil {
		return nil
	}
	n, err := strconv.ParseFloat(m[1], 64)
	if err != nil {
		return nil
	}
	exponent := strings.Index(" KMGT", strings.ToUpper(m[2]))
	b := int64(math.Round(math.Ldexp(n, 10*exponent)))
	return &b
}

// groupID finds or creates a group. A new one is empty until add or move.
func (x *Index) groupID(network, channel, bot string) uint32 {
	key := groupKey{network, channel, bot}
	if id, ok := x.groupIDs[key]; ok {
		return id
	}
	// The names may be parts of a longer message. Do not keep all of it.
	key = groupKey{strings.Clone(network), strings.Clone(channel), strings.Clone(bot)}
	owner := botKey{key.network, Fold(key.bot)}
	slots := x.bots[owner]
	if slots == nil {
		slots = map[int]uint32{}
		x.bots[owner] = slots
	}
	g := group{groupKey: key, slots: slots}
	var id uint32
	if last := len(x.free) - 1; last >= 0 {
		id, x.free = x.free[last], x.free[:last]
		x.groups[id] = g
	} else {
		id = uint32(len(x.groups))
		x.groups = append(x.groups, g)
	}
	x.groupIDs[key] = id
	return id
}

// release takes one pack out of a group and frees the group after the last one.
func (x *Index) release(id uint32) {
	g := &x.groups[id]
	if g.n--; g.n > 0 {
		return
	}
	if len(g.slots) == 0 {
		delete(x.bots, botKey{g.network, Fold(g.bot)})
	}
	delete(x.groupIDs, g.groupKey)
	*g = group{}
	x.free = append(x.free, id)
}

func (x *Index) add(p pack) {
	g := &x.groups[p.group]
	g.n++
	g.slots[p.number] = uint32(len(x.packs))
	x.packs = append(x.packs, p)
	x.generation++
}

func (x *Index) move(p *pack, to uint32) {
	from := p.group
	x.groups[to].n++
	p.group = to
	x.release(from)
	x.generation++
}

// remove fills the gap with the last pack, so callers that walk over packs have
// to start at the end.
func (x *Index) remove(slot uint32) {
	p, last := x.packs[slot], len(x.packs)-1
	if moved := x.packs[last]; int(slot) != last {
		x.packs[slot] = moved
		x.groups[moved.group].slots[moved.number] = slot
	}
	x.packs[last] = pack{}
	x.packs = x.packs[:last]
	delete(x.groups[p.group].slots, p.number)
	x.release(p.group)
	x.generation++
}

func (x *Index) removeWhere(match func(*pack) bool) (n int) {
	for slot := len(x.packs) - 1; slot >= 0; slot-- {
		if match(&x.packs[slot]) {
			x.remove(uint32(slot))
			n++
		}
	}
	return n
}

// Pack is a pack with its origin and the time of its announcement in
// milliseconds.
type Pack struct {
	NetworkID, Channel string
	models.Pack
	UpdatedAt int64
}

func (x *Index) put(v Pack) {
	if v.Filename == "" {
		return
	}
	size := unique.Make(v.Size)
	slot, known := x.bots[botKey{v.NetworkID, Fold(v.Bot)}][v.PackNumber]
	if !known {
		x.add(pack{text: text(v.Filename), size: size, updatedAt: v.UpdatedAt, number: v.PackNumber, group: x.groupID(v.NetworkID, v.Channel, v.Bot)})
		return
	}
	p := &x.packs[slot]
	g := x.groups[p.group]
	age := v.UpdatedAt - p.updatedAt
	if g.channel == v.Channel && p.name() == v.Filename && p.size == size && max(age, -age) < refreshAfter.Milliseconds() {
		return
	}
	if g.channel != v.Channel {
		x.move(p, x.groupID(v.NetworkID, v.Channel, g.bot)) // It keeps its first spelling of the bot.
	}
	if p.name() != v.Filename {
		p.text = text(v.Filename)
	}
	p.size, p.updatedAt = size, v.UpdatedAt
	x.generation++
}

// Announcement is one message in a channel. It can remove a nuked release or one
// pack of a bot, and add packs.
type Announcement struct {
	NetworkID, Channel, Nuked string
	Bot                       string // the sender, for Removed
	Removed                   int    // a pack number, or 0
	Packs                     []models.Pack
	Timestamp                 int64
}

// Apply updates the index with announcements in their order.
func (x *Index) Apply(list []Announcement) {
	if len(list) == 0 {
		return
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	for _, a := range list {
		if a.Nuked != "" {
			x.nuke(a.NetworkID, a.Channel, a.Nuked)
		}
		if a.Removed > 0 {
			x.removePack(a.NetworkID, a.Bot, a.Removed)
		}
		for _, p := range a.Packs {
			x.put(Pack{NetworkID: a.NetworkID, Channel: a.Channel, Pack: p, UpdatedAt: a.Timestamp})
		}
	}
	x.evict()
}

// RemovePack removes one pack of a bot and reports whether it was known.
func (x *Index) RemovePack(network, bot string, number int) bool {
	x.mu.Lock()
	defer x.mu.Unlock()
	return x.removePack(network, bot, number)
}

func (x *Index) removePack(network, bot string, number int) bool {
	slot, known := x.bots[botKey{network, Fold(bot)}][number]
	if known {
		x.remove(slot)
	}
	return known
}

// PruneOlderThan removes the packs that were last announced before a time in
// milliseconds, and returns their number. It keeps packs without a time.
func (x *Index) PruneOlderThan(cutoffUnixMs int64) int {
	x.mu.Lock()
	defer x.mu.Unlock()
	return x.removeWhere(func(p *pack) bool { return p.updatedAt > 0 && p.updatedAt < cutoffUnixMs })
}

// nuke removes a release from a channel, with any file extension.
func (x *Index) nuke(network, channel, release string) {
	channel, release = Fold(channel), Fold(release)
	found := false
	affected := make([]bool, len(x.groups))
	for i, g := range x.groups {
		affected[i] = g.n > 0 && g.network == network && Fold(g.channel) == channel
		found = found || affected[i]
	}
	if !found {
		return
	}
	x.removeWhere(func(p *pack) bool {
		if !affected[p.group] {
			return false
		}
		rest, ok := strings.CutPrefix(p.folded(), release)
		return ok && (rest == "" || rest[0] == '.')
	})
}

// evict removes the oldest packs beyond the limit. It makes room for another
// percent, so that a full index does not have to do this for every new pack.
func (x *Index) evict() {
	if x.max <= 0 || len(x.packs) <= x.max {
		return
	}
	oldest := selection{limit: len(x.packs) - x.max + x.max/100, compare: func(a, b uint32) int { return -x.newest(a, b) }}
	for slot := range x.packs {
		oldest.add(uint32(slot))
	}
	// From the end, because remove moves the last pack.
	slots := oldest.sorted()
	slices.Sort(slots)
	for _, slot := range slices.Backward(slots) {
		x.remove(slot)
	}
}

// Merge adds packs unless the index has a newer copy.
func (x *Index) Merge(list []Pack) {
	x.mu.Lock()
	defer x.mu.Unlock()
	for _, v := range list {
		slot, known := x.bots[botKey{v.NetworkID, Fold(v.Bot)}][v.PackNumber]
		if !known || x.packs[slot].updatedAt < v.UpdatedAt {
			x.put(v)
		}
	}
	x.evict()
}

// Facet is one combination of network, channel and bot with its packs.
type Facet struct {
	NetworkID, Channel, Bot string
	Packs                   int
}

// Facets orders by channel, network and bot. Bots that differ only in ASCII case
// are one facet.
func (x *Index) Facets() []Facet {
	x.mu.RLock()
	defer x.mu.RUnlock()
	facets := make([]Facet, 0, len(x.groupIDs))
	positions := make(map[groupKey]int, len(x.groupIDs))
	for _, g := range x.groups {
		if g.n == 0 {
			continue
		}
		key := groupKey{g.network, g.channel, Fold(g.bot)}
		if i, ok := positions[key]; ok {
			facets[i].Packs += g.n
			continue
		}
		positions[key] = len(facets)
		facets = append(facets, Facet{g.network, g.channel, g.bot, g.n})
	}
	slices.SortFunc(facets, func(a, b Facet) int {
		return cmp.Or(strings.Compare(a.Channel, b.Channel), strings.Compare(a.NetworkID, b.NetworkID), strings.Compare(Fold(a.Bot), Fold(b.Bot)))
	})
	return facets
}

func (x *Index) Len() int {
	x.mu.RLock()
	defer x.mu.RUnlock()
	return len(x.packs)
}

// Info returns the filename and size of a pack.
func (x *Index) Info(network, bot string, number int) (name string, size *int64, known bool) {
	x.mu.RLock()
	defer x.mu.RUnlock()
	slot, known := x.bots[botKey{network, Fold(bot)}][number]
	if !known {
		return "", nil, false
	}
	p := &x.packs[slot]
	return p.name(), sizeBytes(p.size.Value()), true
}

// Drop removes up to limit packs, or moves them to another channel, and returns
// their number.
func (x *Index) Drop(f Facet, moveTo string, limit int) int {
	return x.each(f.NetworkID, f.Bot, limit, func(channel string) bool { return channel == f.Channel }, func(slot uint32) {
		if moveTo == "" {
			x.remove(slot)
			return
		}
		p := &x.packs[slot]
		x.move(p, x.groupID(f.NetworkID, moveTo, x.groups[p.group].bot))
	})
}

// PruneBot removes up to limit packs of a bot, in one channel or in all, and
// returns their number.
func (x *Index) PruneBot(network, bot, channel string, limit int) int {
	channel = Fold(channel)
	return x.each(network, bot, limit, func(c string) bool { return channel == "" || Fold(c) == channel }, x.remove)
}

func (x *Index) each(network, bot string, limit int, in func(channel string) bool, change func(slot uint32)) (n int) {
	x.mu.Lock()
	defer x.mu.Unlock()
	slots := x.bots[botKey{network, Fold(bot)}]
	for number := range slots {
		if n >= limit {
			break
		}
		// Read the position now, because a change can move other packs.
		if slot := slots[number]; in(x.groups[x.packs[slot].group].channel) {
			change(slot)
			n++
		}
	}
	return n
}

// RemoveNetworks removes the packs of networks for which keep is false.
func (x *Index) RemoveNetworks(keep func(id string) bool) int {
	x.mu.Lock()
	defer x.mu.Unlock()
	gone := make([]bool, len(x.groups))
	for i, g := range x.groups {
		gone[i] = g.n > 0 && !keep(g.network)
	}
	if !slices.Contains(gone, true) {
		return 0
	}
	return x.removeWhere(func(p *pack) bool { return gone[p.group] })
}
