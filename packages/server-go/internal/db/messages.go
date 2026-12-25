package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"webircchat/internal/config"
	"webircchat/internal/models"
	"webircchat/internal/parser"
)

var identify = regexp.MustCompile(`(?i)^/?msg\s+nickserv\s+identify\s+(\S+)`)
var identifyCommand = regexp.MustCompile(`(?i)^/?msg\s+nickserv\s+identify\b`)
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

func (d *DB) Message(m models.Message) (models.Message, error) {
	saved, err := d.SaveMessagesBatch([]models.Message{m})
	return saved[0], err
}

const saveMessage = "INSERT INTO messages(networkId,target,type,fromNick,text,timestamp,isMention,detectedPacks,isAnnounce,isSearchReply) VALUES(?,?,?,?,?,?,?,?,?,?)"

// The search index finds the few packs of a release, and pack_facets the
// spellings of the channel. A plain comparison would read every pack of the
// network while chat waits. The unary plus keeps the planner to that order.
const deleteNukedPacks = `DELETE FROM channel_packs WHERE id IN (SELECT rowid FROM pack_search WHERE pack_search MATCH ?)
 AND +networkId=? AND +channel IN (SELECT channel FROM pack_facets WHERE networkId=? AND lower(channel)=?)
 AND (lower(filename)=? OR lower(filename) LIKE ? ESCAPE '\')`

// firstRunes shortens a release to its title for the search index. Each further
// trigram, such as those of "1080p", costs reading a long list. The conditions
// on the filename then compare the full name.
func firstRunes(s string, n int) string {
	for i := range s {
		if n--; n < 0 {
			return s[:i]
		}
	}
	return s
}

const savePack = `INSERT INTO channel_packs(networkId,channel,bot,packNumber,filename,sizeText,sizeBytes,updatedAt)
 VALUES(?,?,?,?,?,NULLIF(?,''),?,?) ON CONFLICT(networkId,bot,packNumber) DO UPDATE SET
 channel=excluded.channel,filename=excluded.filename,sizeText=excluded.sizeText,sizeBytes=excluded.sizeBytes,updatedAt=excluded.updatedAt
 WHERE channel IS NOT excluded.channel OR filename IS NOT excluded.filename OR sizeText IS NOT excluded.sizeText OR sizeBytes IS NOT excluded.sizeBytes
 OR abs(excluded.updatedAt-COALESCE(updatedAt,0))>=?`

// refreshAfter is how old updatedAt gets before a repeated announcement renews
// it. Bots announce the same packs all day, and every renewal writes to disk.
const refreshAfter = 24 * time.Hour

// foldASCII matches the NOCASE collation of targets, which leaves É alone.
func foldASCII(s string) string {
	return strings.Map(func(r rune) rune {
		if 'A' <= r && r <= 'Z' {
			r += 'a' - 'A'
		}
		return r
	}, s)
}

const (
	maxNoise         = 200
	eventTypes       = "('join','part','quit','nick')"
	noiseRows        = "(isAnnounce=1 OR type IN " + eventTypes + ")"
	conversationRows = "(isAnnounce=0 AND type NOT IN " + eventTypes + ")"
)

// pruneChunk bounds how many rows are read and archived at once.
const pruneChunk = 500

// Pruned describes rows of one kind that are about to be deleted from a buffer,
// which are all those with an ID up to LastID.
type Pruned struct {
	NetworkID, Target string
	Noise             bool
	LastID            int64
	// Messages holds the rows, oldest first. It is empty for noise.
	Messages []models.Message
}

// SaveMessagesBatch writes messages and their packs in one transaction, then
// prunes their buffers when due. It returns copies with their new IDs, or saves
// nothing.
func (d *DB) SaveMessagesBatch(batch []models.Message) ([]models.Message, error) {
	batch = slices.Clone(batch)
	if len(batch) == 0 {
		return batch, nil
	}
	d.pruning.Lock()
	defer d.pruning.Unlock()
	due, err := d.insertMessages(batch)
	if err != nil {
		return batch, err
	}
	for _, b := range due {
		// The batch is saved, so its caller must not see an error and retry.
		if err := d.prune(b); err != nil {
			slog.Error("Cannot prune messages", "target", b.Target, "error", err)
		}
	}
	return batch, nil
}

// insertMessages sets the new IDs in batch and returns the buffers to prune.
func (d *DB) insertMessages(batch []models.Message) ([]expired, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	counts := map[Buffer]added{}
	err := d.transaction(func(tx *sql.Tx) error {
		insert, err := tx.Prepare(saveMessage)
		if err != nil {
			return err
		}
		defer insert.Close()
		var upsert *sql.Stmt
		for i := range batch {
			m := &batch[i]
			if m.DetectedPacks == nil {
				m.DetectedPacks = []models.Pack{}
			}
			packs, err := json.Marshal(m.DetectedPacks)
			if err != nil {
				return err
			}
			res, err := insert.Exec(m.NetworkID, m.Target, m.Type, m.FromNick, m.Text, m.Timestamp, m.IsMention, string(packs), m.IsAnnounce, m.IsSearchReply)
			if err != nil {
				return err
			}
			if m.ID, err = res.LastInsertId(); err != nil {
				return err
			}
			buffer := Buffer{m.NetworkID, foldASCII(m.Target)}
			count := counts[buffer]
			if m.IsAnnounce || m.IsChannelEvent() {
				count.noise++
			} else {
				count.chat++
			}
			counts[buffer] = count
			isChannel := strings.HasPrefix(m.Target, "#") || strings.HasPrefix(m.Target, "&")
			if isChannel && (m.Type == "privmsg" || m.Type == "notice") {
				if rel := parser.ParseNukedRelease(m.Text); rel != "" {
					rel = foldASCII(rel)
					if _, err := tx.Exec(deleteNukedPacks, "filename : "+phrase(firstRunes(rel, 24)), m.NetworkID, m.NetworkID, buffer.Target, rel, escapeLike.Replace(rel)+".%"); err != nil {
						return err
					}
				}
			}
			for _, p := range m.DetectedPacks {
				if p.Filename == "" {
					continue
				}
				if upsert == nil {
					if upsert, err = tx.Prepare(savePack); err != nil {
						return err
					}
					defer upsert.Close()
				}
				if _, err = upsert.Exec(m.NetworkID, m.Target, p.Bot, p.PackNumber, p.Filename, p.Size, sizeBytes(p.Size), m.Timestamp, refreshAfter.Milliseconds()); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	var due []expired
	for b, count := range counts {
		previous, seen := d.sincePrune[b]
		count.noise += previous.noise
		count.chat += previous.chat
		e := expired{Buffer: b, noise: !seen || count.noise >= d.slack(), chat: !seen || count.chat >= d.slack()}
		if e.noise {
			count.noise = 0
		}
		if e.chat {
			count.chat = 0
		}
		if e.noise || e.chat {
			due = append(due, e)
		}
		d.sincePrune[b] = count
	}
	return due, nil
}

// added counts new rows of a buffer by kind.
type added struct{ noise, chat int }

// expired names the kinds of rows to prune from a buffer.
type expired struct {
	Buffer
	noise, chat bool
}

// slack is how many rows of a kind a buffer may gain before it is pruned.
// Pruning syncs the text archive, so doing it for every message is slow. Small
// history limits are exact.
func (d *DB) slack() int {
	if d.history < 100 {
		return 1
	}
	return 50
}

// prune deletes the oldest rows beyond the separate limits for conversation
// and noise (XDCC announces and channel events).
func (d *DB) prune(b expired) error {
	id, target := b.NetworkID, b.Target
	excess := func(bucket string, keep int) (last int64, err error) {
		err = d.reader.QueryRow("SELECT id FROM messages WHERE networkId=? AND target=? AND "+bucket+" ORDER BY id DESC LIMIT 1 OFFSET ?", id, target, keep).Scan(&last)
		if errors.Is(err, sql.ErrNoRows) {
			err = nil
		}
		return last, err
	}
	remove := func(bucket string, p Pruned) error {
		if d.OnPrune != nil {
			if err := d.OnPrune(p); err != nil {
				return err
			}
		}
		_, err := d.sql.Exec("DELETE FROM messages WHERE networkId=? AND target=? AND "+bucket+" AND id<=?", id, target, p.LastID)
		return err
	}
	if b.noise {
		last, err := excess(noiseRows, min(d.history, maxNoise))
		if err == nil && last > 0 {
			err = remove(noiseRows, Pruned{NetworkID: id, Target: target, Noise: true, LastID: last})
		}
		if err != nil {
			return err
		}
	}
	if !b.chat {
		return nil
	}
	last, err := excess(conversationRows, d.history)
	if err != nil || last == 0 {
		return err
	}
	for {
		rows, err := d.messages(id, target, conversationRows+" AND id<=? ORDER BY id LIMIT ?", last, pruneChunk)
		if err != nil || len(rows) == 0 {
			return err
		}
		if err = remove(conversationRows, Pruned{NetworkID: id, Target: target, LastID: rows[len(rows)-1].ID, Messages: rows}); err != nil {
			return err
		}
	}
}

func (d *DB) ClearMessages(id, target string) error {
	_, err := d.sql.Exec("DELETE FROM messages WHERE networkId=? AND target=?", id, target)
	return err
}

// NickServSecrets lists the passwords that NickServ replies may echo.
func (d *DB) NickServSecrets(id string) []string {
	secrets := []string{d.Settings().DefaultNickServPassword}
	if n, err := d.Network(id); err == nil {
		for _, cmd := range n.PerformCommands {
			if m := identify.FindStringSubmatch(strings.TrimSpace(cmd)); m != nil {
				secrets = append(secrets, m[1])
			}
		}
	}
	return secrets
}

func (d *DB) History(id, target string, before int64, limit int) ([]models.Message, error) {
	messages, err := d.messages(id, target, "id<? ORDER BY id DESC LIMIT ?", before, limit)
	slices.Reverse(messages)
	return messages, err
}

// FilteredHistory counts only visible rows toward the page size.
func (d *DB) FilteredHistory(id, target string, before int64, limit int, visible func(models.Message) bool) ([]models.Message, error) {
	batchSize := max(200, 2*limit)
	page := make([]models.Message, 0, limit)
	for len(page) < limit {
		rows, err := d.messages(id, target, "id<? ORDER BY id DESC LIMIT ?", before, batchSize)
		if err != nil {
			return nil, err
		}
		for _, m := range rows {
			if visible(m) {
				page = append(page, m)
				if len(page) == limit {
					break
				}
			}
		}
		if len(rows) < batchSize {
			break
		}
		before = rows[len(rows)-1].ID
	}
	slices.Reverse(page)
	return page, nil
}

// MessagesBefore returns a buffer's messages older than cutoffMs in
// chronological order.
func (d *DB) MessagesBefore(id, target string, cutoffMs int64) ([]models.Message, error) {
	return d.messages(id, target, "timestamp<? ORDER BY timestamp,id", cutoffMs)
}

// DeleteMessagesBefore keeps the messages from cutoffMs on.
func (d *DB) DeleteMessagesBefore(id, target string, cutoffMs int64) error {
	_, err := d.sql.Exec("DELETE FROM messages WHERE networkId=? AND target=? AND timestamp < ?", id, target, cutoffMs)
	return err
}

type Buffer struct{ NetworkID, Target string }

// BuffersBefore lists the buffers that have messages older than cutoffMs.
func (d *DB) BuffersBefore(cutoffMs int64) ([]Buffer, error) {
	return list(d.reader, func(r scanner) (Buffer, error) { var b Buffer; err := r.Scan(&b.NetworkID, &b.Target); return b, err },
		"SELECT networkId,target FROM messages WHERE timestamp < ? GROUP BY networkId,target ORDER BY networkId,target", cutoffMs)
}

// messages masks NickServ credentials in every row it returns.
func (d *DB) messages(id, target, filter string, args ...any) ([]models.Message, error) {
	var secrets []string
	nickserv := strings.EqualFold(target, "NickServ")
	if nickserv {
		secrets = d.NickServSecrets(id)
	}
	return list(d.reader, func(r scanner) (models.Message, error) {
		var m models.Message
		var packs string
		err := r.Scan(&m.ID, &m.NetworkID, &m.Target, &m.Type, &m.FromNick, &m.Text, &m.Timestamp, &m.IsMention, &packs, &m.IsAnnounce, &m.IsSearchReply)
		if err == nil {
			err = json.Unmarshal([]byte(packs), &m.DetectedPacks)
		}
		if nickserv {
			if strings.EqualFold(m.FromNick, "NickServ") {
				m.Text = parser.MaskNickServReply(m.Text, secrets)
			} else {
				m.Text = parser.MaskNickServCommand(m.Text)
			}
		}
		return m, err
	}, `SELECT id,networkId,target,type,fromNick,text,CAST(timestamp AS INTEGER),CAST(isMention AS INTEGER),detectedPacks,isAnnounce,isSearchReply FROM messages
 WHERE networkId=? AND target=? AND `+filter, append([]any{id, target}, args...)...)
}

func (d *DB) PackCount() (int, error) {
	return d.packCount(context.Background())
}

func (d *DB) packCount(ctx context.Context) (n int, err error) {
	err = d.searcher.QueryRowContext(ctx, "SELECT COALESCE(SUM(n),0) FROM pack_facets").Scan(&n)
	return n, err
}

func (d *DB) PackInfo(id, bot string, number int) (string, *int64, error) {
	var name string
	var size *int64
	err := d.reader.QueryRow("SELECT filename,CAST(sizeBytes AS INTEGER) FROM channel_packs WHERE networkId=? AND bot=? AND packNumber=?", id, bot, number).Scan(&name, &size)
	return name, size, err
}

func (d *DB) ChannelBots(id, channel string) ([]string, error) {
	facets, err := d.PackFacets(context.Background())
	bots := []string{}
	for _, f := range facets {
		if f.NetworkID == id && strings.EqualFold(f.Channel, channel) {
			bots = append(bots, f.Bot)
		}
	}
	return bots, err
}

// MarkLeft remembers when the user left a channel, across restarts.
func (d *DB) MarkLeft(id, channel string, at time.Time) error {
	_, err := d.sql.Exec("INSERT INTO left_channels VALUES(?,?,?) ON CONFLICT DO NOTHING", id, channel, at.UnixMilli())
	return err
}

func (d *DB) ClearLeft(id, channel string) error {
	_, err := d.sql.Exec("DELETE FROM left_channels WHERE networkId=? AND channel=?", id, channel)
	return err
}

func (d *DB) LeftChannels(id string) (map[string]time.Time, error) {
	type row struct {
		channel string
		at      int64
	}
	rows, err := list(d.reader, func(r scanner) (v row, err error) { err = r.Scan(&v.channel, &v.at); return v, err },
		"SELECT channel,leftAt FROM left_channels WHERE networkId=?", id)
	left := map[string]time.Time{}
	for _, v := range rows {
		left[v.channel] = time.UnixMilli(v.at)
	}
	return left, err
}

// DropPacks deletes up to limit packs, or moves them to another channel, and
// returns their number. Small steps keep chat responsive during large removals.
func (d *DB) DropPacks(f PackFacet, moveTo string, limit int) (int, error) {
	const packs = " WHERE id IN (SELECT id FROM channel_packs WHERE channel=? AND networkId=? AND bot=? LIMIT ?)"
	query, args := "DELETE FROM channel_packs"+packs, []any{f.Channel, f.NetworkID, f.Bot, limit}
	if moveTo != "" {
		query, args = "UPDATE channel_packs SET channel=?"+packs, append([]any{moveTo}, args...)
	}
	res, err := d.sql.Exec(query, args...)
	if err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	return int(n), err
}

const pruneBotPacks = `DELETE FROM channel_packs WHERE id IN (SELECT id FROM channel_packs WHERE networkId=? AND bot=?
 AND channel IN (SELECT channel FROM pack_facets WHERE networkId=? AND bot=? AND (?='' OR channel=? COLLATE NOCASE)) LIMIT ?)`

// PruneBotPacks deletes up to limit packs of a bot, in one channel or in all,
// and returns their number.
func (d *DB) PruneBotPacks(id, bot, channel string, limit int) (int, error) {
	res, err := d.sql.Exec(pruneBotPacks, id, bot, id, bot, channel, channel, limit)
	if err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	return int(n), err
}

// SaveNickServLogin replaces the network's NickServ IDENTIFY perform command.
func (d *DB) SaveNickServLogin(id, password string) error {
	n, err := d.Network(id)
	if err != nil {
		return err
	}
	commands := slices.DeleteFunc(n.PerformCommands, func(cmd string) bool { return identifyCommand.MatchString(strings.TrimSpace(cmd)) })
	patch, err := config.Fields(map[string]any{"performCommands": append(commands, "/msg NickServ IDENTIFY "+password)})
	if err == nil {
		_, err = d.SaveNetwork(id, patch)
	}
	return err
}
