package db

import (
	"cmp"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"strings"

	"webircchat/internal/config"
	"webircchat/internal/models"
	"webircchat/internal/packs"
	"webircchat/internal/parser"
)

var identify = regexp.MustCompile(`(?i)^/?msg\s+nickserv\s+identify\s+(\S+)`)
var identifyCommand = regexp.MustCompile(`(?i)^/?msg\s+nickserv\s+identify\b`)

func (d *DB) Message(m models.Message) (models.Message, error) {
	saved, err := d.SaveMessagesBatch([]models.Message{m})
	return saved[0], err
}

const saveMessage = "INSERT INTO messages(id,networkId,target,type,fromNick,text,timestamp,isMention,detectedPacks,isSearchReply) VALUES(?,?,?,?,?,?,?,?,?,?)"

// pruneChunk bounds how many rows are read and archived at once.
const pruneChunk = 500

// Pruned describes messages of one kind that leave a buffer, which are all those
// with an ID up to LastID. Noise is already gone from memory.
type Pruned struct {
	NetworkID, Target string
	Noise             bool
	LastID            int64
	// Messages holds the rows, oldest first. It is empty for noise.
	Messages []models.Message
}

// SaveMessagesBatch writes conversation in one transaction and keeps noise in
// memory. It indexes the packs of both and prunes buffers when due. It returns
// copies with their new IDs, or saves nothing. A batch of only noise does not
// use the database at all.
func (d *DB) SaveMessagesBatch(batch []models.Message) ([]models.Message, error) {
	batch = slices.Clone(batch)
	if len(batch) == 0 {
		return batch, nil
	}
	d.pruning.Lock()
	defer d.pruning.Unlock()
	due, dropped, err := d.addMessages(batch)
	if err != nil {
		return batch, err
	}
	// The batch is saved, so its caller must not see an error and retry.
	for b, last := range dropped {
		if d.OnPrune == nil {
			break
		}
		if err := d.OnPrune(Pruned{NetworkID: b.NetworkID, Target: b.Target, Noise: true, LastID: last}); err != nil {
			slog.Error("Cannot prune announces", "target", b.Target, "error", err)
		}
	}
	for _, b := range due {
		if err := d.prune(b); err != nil {
			slog.Error("Cannot prune messages", "target", b.Target, "error", err)
		}
	}
	return batch, nil
}

// addMessages sets the new IDs in batch. It returns the buffers whose
// conversation to prune, and the last ID of the noise that others dropped.
func (d *DB) addMessages(batch []models.Message) (due []Buffer, dropped map[Buffer]int64, err error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	counts := map[Buffer]int{}
	var announcements []packs.Announcement
	id := d.lastID.Load()
	for i := range batch {
		m := &batch[i]
		id++
		m.ID = id
		if m.DetectedPacks == nil {
			m.DetectedPacks = []models.Pack{}
		}
		if !isNoise(*m) {
			counts[Buffer{m.NetworkID, packs.Fold(m.Target)}]++
		} else if !d.noise.hasNetwork(m.NetworkID) {
			return nil, nil, fmt.Errorf("unknown network %q", m.NetworkID)
		}
		a := packs.Announcement{NetworkID: m.NetworkID, Channel: m.Target, Packs: m.DetectedPacks, Timestamp: m.Timestamp}
		isChannel := strings.HasPrefix(m.Target, "#") || strings.HasPrefix(m.Target, "&")
		if isChannel && (m.Type == "privmsg" || m.Type == "notice") {
			a.Nuked = parser.ParseNukedRelease(m.Text)
			a.Bot, a.Removed = m.FromNick, parser.ParseRemovedPack(m.Text)
		}
		if a.Nuked != "" || a.Removed > 0 || len(a.Packs) > 0 {
			announcements = append(announcements, a)
		}
	}
	if len(counts) > 0 {
		if err = d.transaction(func(tx *sql.Tx) error { return insertMessages(tx, batch) }); err != nil {
			return nil, nil, err
		}
	}
	// Still under mu, so that nothing of a network can arrive after its deletion.
	dropped = d.noise.add(batch)
	d.packs.Apply(announcements)
	d.lastID.Store(id)
	for b, count := range counts {
		previous, seen := d.sincePrune[b]
		if count += previous; !seen || count >= d.slack() {
			count = 0
			due = append(due, b)
		}
		d.sincePrune[b] = count
	}
	return due, dropped, nil
}

// insertMessages writes the conversation in batch.
func insertMessages(tx *sql.Tx, batch []models.Message) error {
	insert, err := tx.Prepare(saveMessage)
	if err != nil {
		return err
	}
	defer insert.Close()
	for _, m := range batch {
		if isNoise(m) {
			continue
		}
		detected, err := json.Marshal(m.DetectedPacks)
		if err != nil {
			return err
		}
		if _, err = insert.Exec(m.ID, m.NetworkID, m.Target, m.Type, m.FromNick, m.Text, m.Timestamp, m.IsMention, string(detected), m.IsSearchReply); err != nil {
			return err
		}
	}
	return nil
}

// slack is how many messages a buffer may gain before it is pruned. Pruning
// syncs the text archive, so doing it for every message is slow. Small history
// limits are exact.
func (d *DB) slack() int {
	if d.history < 100 {
		return 1
	}
	return 50
}

// prune deletes the oldest conversation beyond the history limit.
func (d *DB) prune(b Buffer) error {
	var last int64
	err := d.reader.QueryRow("SELECT id FROM messages WHERE networkId=? AND target=? ORDER BY id DESC LIMIT 1 OFFSET ?", b.NetworkID, b.Target, d.history).Scan(&last)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	for err == nil {
		var rows []models.Message
		rows, err = d.messages(b.NetworkID, b.Target, "id<=? ORDER BY id LIMIT ?", last, pruneChunk)
		if err != nil || len(rows) == 0 {
			return err
		}
		p := Pruned{NetworkID: b.NetworkID, Target: b.Target, LastID: rows[len(rows)-1].ID, Messages: rows}
		if d.OnPrune != nil {
			if err = d.OnPrune(p); err != nil {
				return err
			}
		}
		_, err = d.sql.Exec("DELETE FROM messages WHERE networkId=? AND target=? AND id<=?", p.NetworkID, p.Target, p.LastID)
	}
	return err
}

func (d *DB) ClearMessages(id, target string) error {
	_, err := d.sql.Exec("DELETE FROM messages WHERE networkId=? AND target=?", id, target)
	if err == nil {
		d.noise.remove(id, target, func(models.Message) bool { return true })
	}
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

// History returns the last messages with an ID below before, oldest first.
func (d *DB) History(id, target string, before int64, limit int) ([]models.Message, error) {
	before = d.savedBefore(before)
	messages, err := d.messages(id, target, "id<? ORDER BY id DESC LIMIT ?", before, limit)
	if err != nil {
		return nil, err
	}
	noise := d.noise.list(id, target, func(m models.Message) bool { return m.ID < before })
	return latest(messages, noise, limit), nil
}

// FilteredHistory counts only visible rows toward the page size.
func (d *DB) FilteredHistory(id, target string, before int64, limit int, visible func(models.Message) bool) ([]models.Message, error) {
	before = d.savedBefore(before)
	noise := d.noise.list(id, target, func(m models.Message) bool { return m.ID < before && visible(m) })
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
	return latest(page, noise, limit), nil
}

// savedBefore limits a page to messages that are complete in the database and in
// memory. Otherwise a batch that is saved between reading the two could leave a
// gap below its last message, and clients only ask for older ones.
func (d *DB) savedBefore(before int64) int64 { return min(before, d.lastID.Load()+1) }

// latest merges noise into conversation and returns the last messages by ID,
// oldest first.
func latest(conversation, noise []models.Message, limit int) []models.Message {
	all := append(conversation, noise...)
	slices.SortFunc(all, func(a, b models.Message) int { return cmp.Compare(a.ID, b.ID) })
	return all[max(0, len(all)-limit):]
}

// MessagesBefore returns a buffer's messages older than cutoffMs in
// chronological order.
func (d *DB) MessagesBefore(id, target string, cutoffMs int64) ([]models.Message, error) {
	messages, err := d.messages(id, target, "timestamp<?", cutoffMs)
	if err != nil {
		return nil, err
	}
	messages = append(messages, d.noise.list(id, target, func(m models.Message) bool { return m.Timestamp < cutoffMs })...)
	slices.SortFunc(messages, func(a, b models.Message) int {
		return cmp.Or(cmp.Compare(a.Timestamp, b.Timestamp), cmp.Compare(a.ID, b.ID))
	})
	return messages, nil
}

// DeleteMessagesBefore keeps the messages from cutoffMs on.
func (d *DB) DeleteMessagesBefore(id, target string, cutoffMs int64) error {
	_, err := d.sql.Exec("DELETE FROM messages WHERE networkId=? AND target=? AND timestamp < ?", id, target, cutoffMs)
	if err == nil {
		d.noise.remove(id, target, func(m models.Message) bool { return m.Timestamp < cutoffMs })
	}
	return err
}

type Buffer struct{ NetworkID, Target string }

// BuffersBefore lists the buffers that have messages older than cutoffMs.
func (d *DB) BuffersBefore(cutoffMs int64) ([]Buffer, error) {
	buffers, err := list(d.reader, func(r scanner) (Buffer, error) { var b Buffer; err := r.Scan(&b.NetworkID, &b.Target); return b, err },
		"SELECT networkId,target FROM messages WHERE timestamp < ? GROUP BY networkId,target ORDER BY networkId,target", cutoffMs)
	for _, b := range d.noise.buffersBefore(cutoffMs) {
		if !slices.ContainsFunc(buffers, func(o Buffer) bool {
			return o.NetworkID == b.NetworkID && packs.Fold(o.Target) == packs.Fold(b.Target)
		}) {
			buffers = append(buffers, b)
		}
	}
	return buffers, err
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
		var detected string
		err := r.Scan(&m.ID, &m.NetworkID, &m.Target, &m.Type, &m.FromNick, &m.Text, &m.Timestamp, &m.IsMention, &detected, &m.IsSearchReply)
		if err == nil {
			err = json.Unmarshal([]byte(detected), &m.DetectedPacks)
		}
		if nickserv {
			if strings.EqualFold(m.FromNick, "NickServ") {
				m.Text = parser.MaskNickServReply(m.Text, secrets)
			} else {
				m.Text = parser.MaskNickServCommand(m.Text)
			}
		}
		return m, err
	}, `SELECT id,networkId,target,type,fromNick,text,CAST(timestamp AS INTEGER),CAST(isMention AS INTEGER),detectedPacks,isSearchReply FROM messages
 WHERE networkId=? AND target=? AND `+filter, append([]any{id, target}, args...)...)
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
