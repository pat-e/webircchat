package db

import (
	"database/sql"
	"encoding/json"
	"maps"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"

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

const saveMessage = "INSERT INTO messages(networkId,target,type,fromNick,text,timestamp,isMention,detectedPacks) VALUES(?,?,?,?,?,?,?,?)"

const savePack = `INSERT INTO channel_packs(networkId,channel,bot,packNumber,filename,sizeText,sizeBytes,updatedAt)
 VALUES(?,?,?,?,?,NULLIF(?,''),?,?) ON CONFLICT(networkId,bot,packNumber) DO UPDATE SET
 channel=excluded.channel,filename=excluded.filename,sizeText=excluded.sizeText,sizeBytes=excluded.sizeBytes,updatedAt=excluded.updatedAt`

// SaveMessagesBatch writes messages, their packs and any history pruning in
// one transaction. It returns copies with their new IDs, or saves nothing.
func (d *DB) SaveMessagesBatch(batch []models.Message) ([]models.Message, error) {
	batch = slices.Clone(batch)
	if len(batch) == 0 {
		return batch, nil
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	type buffer struct{ network, target string }
	added := map[buffer]int{}
	pruned := map[string]int{}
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
			res, err := insert.Exec(m.NetworkID, m.Target, m.Type, m.FromNick, m.Text, m.Timestamp, m.IsMention, string(packs))
			if err != nil {
				return err
			}
			if m.ID, err = res.LastInsertId(); err != nil {
				return err
			}
			added[buffer{m.NetworkID, strings.ToLower(m.Target)}]++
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
				if _, err = upsert.Exec(m.NetworkID, m.Target, p.Bot, p.PackNumber, p.Filename, p.Size, sizeBytes(p.Size), m.Timestamp); err != nil {
					return err
				}
			}
		}
		for b, count := range added {
			key := b.network + "\n" + b.target
			previous, seen := d.sincePrune[key]
			count += previous
			if d.history < 100 || !seen || count >= 100 {
				_, err := tx.Exec(`DELETE FROM messages WHERE networkId=? AND target=? AND id <=
 (SELECT id FROM messages WHERE networkId=? AND target=? ORDER BY id DESC LIMIT 1 OFFSET ?)`, b.network, b.target, b.network, b.target, d.history)
				if err != nil {
					return err
				}
			}
			pruned[key] = count % 100
		}
		return nil
	})
	if err == nil {
		maps.Copy(d.sincePrune, pruned)
	}
	return batch, err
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
	return list(d.sql, func(r scanner) (Buffer, error) { var b Buffer; err := r.Scan(&b.NetworkID, &b.Target); return b, err },
		"SELECT networkId,target FROM messages WHERE timestamp < ? GROUP BY networkId,target ORDER BY networkId,target", cutoffMs)
}

// messages masks NickServ credentials in every row it returns.
func (d *DB) messages(id, target, filter string, args ...any) ([]models.Message, error) {
	var secrets []string
	nickserv := strings.EqualFold(target, "NickServ")
	if nickserv {
		secrets = d.NickServSecrets(id)
	}
	return list(d.sql, func(r scanner) (models.Message, error) {
		var m models.Message
		var packs string
		err := r.Scan(&m.ID, &m.NetworkID, &m.Target, &m.Type, &m.FromNick, &m.Text, &m.Timestamp, &m.IsMention, &packs)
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
	}, `SELECT id,networkId,target,type,fromNick,text,CAST(timestamp AS INTEGER),CAST(isMention AS INTEGER),detectedPacks FROM messages
 WHERE networkId=? AND target=? AND `+filter, append([]any{id, target}, args...)...)
}

func (d *DB) PackCount() (int, error) {
	var n int
	err := d.sql.QueryRow("SELECT COUNT(*) FROM channel_packs").Scan(&n)
	return n, err
}

func (d *DB) PackInfo(id, bot string, number int) (string, *int64, error) {
	var name string
	var size *int64
	err := d.sql.QueryRow("SELECT filename,CAST(sizeBytes AS INTEGER) FROM channel_packs WHERE networkId=? AND bot=? AND packNumber=?", id, bot, number).Scan(&name, &size)
	return name, size, err
}

func (d *DB) ChannelBots(id, channel string) ([]string, error) {
	return list(d.sql, func(r scanner) (string, error) { var bot string; err := r.Scan(&bot); return bot, err },
		"SELECT DISTINCT bot FROM channel_packs WHERE networkId=? AND channel=? COLLATE NOCASE", id, channel)
}

func (d *DB) PruneBotPacks(id, bot, channel string) error {
	_, err := d.sql.Exec("DELETE FROM channel_packs WHERE networkId=? AND bot=? AND (?='' OR channel=? COLLATE NOCASE)", id, bot, channel, channel)
	return err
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
