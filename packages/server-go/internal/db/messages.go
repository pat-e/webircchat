package db

import (
	"database/sql"
	"encoding/json"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"webircchat/internal/models"
	"webircchat/internal/parser"
)

var identify = regexp.MustCompile(`(?i)^/?msg\s+nickserv\s+identify\s+(\S+)`)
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
	d.mu.Lock()
	defer d.mu.Unlock()
	key := m.NetworkID + "\n" + strings.ToLower(m.Target)
	prev, seen := d.sincePrune[key]
	if m.DetectedPacks == nil {
		m.DetectedPacks = []models.Pack{}
	}
	packs, err := json.Marshal(m.DetectedPacks)
	if err != nil {
		return m, err
	}
	err = d.transaction(func(tx *sql.Tx) error {
		res, err := tx.Exec("INSERT INTO messages(networkId,target,type,fromNick,text,timestamp,isMention,detectedPacks) VALUES(?,?,?,?,?,?,?,?)", m.NetworkID, m.Target, m.Type, m.FromNick,
			m.Text, m.Timestamp, m.IsMention, string(packs))
		if err != nil {
			return err
		}
		m.ID, err = res.LastInsertId()
		if err != nil {
			return err
		}
		if d.history < 100 || !seen || prev+1 >= 100 {
			_, err = tx.Exec(`DELETE FROM messages WHERE networkId=? AND target=? AND id <=
 (SELECT id FROM messages WHERE networkId=? AND target=? ORDER BY id DESC LIMIT 1 OFFSET ?)`, m.NetworkID, m.Target, m.NetworkID, m.Target, d.history)
			if err != nil {
				return err
			}
		}
		for _, p := range m.DetectedPacks {
			if p.Filename == "" {
				continue
			}
			_, err = tx.Exec(`INSERT INTO channel_packs(networkId,channel,bot,packNumber,filename,sizeText,sizeBytes,updatedAt)
 VALUES(?,?,?,?,?,NULLIF(?,''),?,?) ON CONFLICT(networkId,bot,packNumber) DO UPDATE SET
 channel=excluded.channel,filename=excluded.filename,sizeText=excluded.sizeText,sizeBytes=excluded.sizeBytes,updatedAt=excluded.updatedAt`,
				m.NetworkID, m.Target, p.Bot, p.PackNumber, p.Filename, p.Size, sizeBytes(p.Size), m.Timestamp)
			if err != nil {
				return err
			}
		}
		return nil
	})
	if err == nil {
		d.sincePrune[key] = (prev + 1) % 100
	}
	return m, err
}

func (d *DB) History(id, target string, before int64, limit int) ([]models.Message, error) {
	var secrets []string
	nickserv := strings.EqualFold(target, "NickServ")
	if nickserv {
		secrets = append(secrets, d.Settings().DefaultNickServPassword)
		n, err := d.Network(id)
		if err == nil {
			for _, cmd := range n.PerformCommands {
				if m := identify.FindStringSubmatch(strings.TrimSpace(cmd)); m != nil {
					secrets = append(secrets, m[1])
				}
			}
		}
	}
	messages, err := list(d.sql, func(r scanner) (models.Message, error) {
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
 WHERE networkId=? AND target=? AND id<? ORDER BY id DESC LIMIT ?`, id, target, before, limit)
	slices.Reverse(messages)
	return messages, err
}

var escapeLike = strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`)

func (d *DB) Search(q string) ([]models.SearchResult, error) {
	const match = `(filename LIKE ? ESCAPE '\' OR bot LIKE ? ESCAPE '\' OR channel LIKE ? ESCAPE '\')`
	terms := []string{}
	args := []any{}
	seen := map[string]bool{}
	for _, term := range strings.Fields(q) {
		if seen[term] {
			continue
		}
		seen[term] = true
		pattern := "%" + escapeLike.Replace(term) + "%"
		terms = append(terms, match)
		args = append(args, pattern, pattern, pattern)
		if len(terms) == 20 {
			break
		}
	}
	query := `SELECT host,networkId,channel,bot,CAST(packNumber AS INTEGER),filename,sizeText,CAST(sizeBytes AS INTEGER)
 FROM channel_packs JOIN networks ON networks.id=networkId`
	if len(terms) > 0 {
		query += " WHERE " + strings.Join(terms, " AND ")
	}
	return list(d.sql, func(r scanner) (models.SearchResult, error) {
		s := models.SearchResult{Source: "local"}
		err := r.Scan(&s.Host, &s.NetworkID, &s.Channel, &s.Bot, &s.PackNumber, &s.Filename, &s.Size, &s.SizeBytes)
		return s, err
	}, query+" ORDER BY updatedAt DESC LIMIT 500", args...)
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
