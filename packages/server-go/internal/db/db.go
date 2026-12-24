package db

import (
	"cmp"
	"database/sql"
	_ "embed"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	_ "modernc.org/sqlite"
	"webircchat/internal/config"
	"webircchat/internal/models"
	"webircchat/internal/parser"
)

//go:embed schema.sql
var schema string

//go:embed search.sql
var searchSchema string

type DB struct {
	sql *sql.DB
	// reader serves pack searches, so that a slow one cannot hold up chat.
	reader *sql.DB
	shrink chan struct{}
	// UntrackedLeft is set once, when the database predates left_channels.
	UntrackedLeft bool
	// Serialize read-modify-write operations and advance pruning only on commit.
	mu                 sync.Mutex
	settings, defaults models.Settings
	history            int
	sincePrune         map[string]int
	// pruning serializes reading, archiving and deleting expired rows. Always
	// take it before mu.
	pruning sync.Mutex
	// OnPrune runs before rows beyond the history limit are deleted. An error
	// keeps them until the buffer is pruned again. It runs without a transaction
	// but must not save or prune messages. Set it before use.
	OnPrune func(Pruned) error
}

func Open(c config.Config) (*DB, error) {
	if err := os.MkdirAll(c.ConfigDir, 0755); err != nil {
		return nil, err
	}
	path := filepath.Join(c.ConfigDir, "webircchat.db")
	conn, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	// v1 uses one connection. Keep its connection-local PRAGMAs on all queries.
	conn.SetMaxOpenConns(1)
	d := &DB{sql: conn, defaults: c.Defaults, history: c.History, sincePrune: map[string]int{}, shrink: make(chan struct{}, 1)}
	if err = d.initialize(); err != nil {
		conn.Close()
		return nil, err
	}
	if err = d.allowShrinking(path); err != nil {
		slog.Warn("Cannot convert the database yet, so it will not shrink", "error", err)
	}
	d.reader, err = sql.Open("sqlite", path+"?_pragma=query_only(1)&_pragma=busy_timeout(5000)&_pragma=temp_store(2)&_pragma=cache_size(-8000)")
	if err != nil {
		conn.Close()
		return nil, err
	}
	d.reader.SetMaxOpenConns(4)
	return d, nil
}

// Close ends with the writer, whose last connection checkpoints the WAL.
func (d *DB) Close() error { return errors.Join(d.reader.Close(), d.sql.Close()) }

func (d *DB) initialize() error {
	var tracked bool
	if err := d.sql.QueryRow("SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE name='left_channels')").Scan(&tracked); err != nil {
		return err
	}
	d.UntrackedLeft = !tracked
	if _, err := d.sql.Exec(schema); err != nil {
		return err
	}
	return d.transaction(func(tx *sql.Tx) error {
		for _, m := range []struct{ table, column, kind string }{
			{"xdcc_transfers", "autoResume", "INTEGER"}, {"networks", "saslEnabled", "INTEGER"}, {"networks", "saslUseNickServ", "INTEGER"},
			{"messages", "isAnnounce", "INTEGER NOT NULL"},
			{"messages", "isSearchReply", "INTEGER NOT NULL"},
		} {
			var exists bool
			if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM pragma_table_info(?) WHERE name=?)", m.table, m.column).Scan(&exists); err != nil {
				return err
			}
			if exists {
				continue
			}
			if _, err := tx.Exec("ALTER TABLE " + m.table + " ADD COLUMN " + m.column + " " + m.kind + " DEFAULT 0"); err != nil {
				return err
			}
			if m.column == "saslEnabled" {
				if _, err := tx.Exec("UPDATE networks SET saslEnabled=1 WHERE COALESCE(saslUsername,'') != ''"); err != nil {
					return err
				}
			}
			if m.column == "isAnnounce" {
				if err := markAnnounces(tx); err != nil {
					return err
				}
			}
		}
		// Upgraded databases have the column only now, so this is not in the schema.
		if _, err := tx.Exec("CREATE INDEX IF NOT EXISTS messages_prune ON messages(networkId,target,isAnnounce,id)"); err != nil {
			return err
		}
		// Keep browsing and filter facets fast on large pack indexes.
		for _, index := range []string{
			"channel_packs_updated ON channel_packs(updatedAt DESC)",
			"channel_packs_channel_updated ON channel_packs(channel, updatedAt DESC)",
			"channel_packs_facets ON channel_packs(channel, networkId, bot)",
			"channel_packs_bot_updated ON channel_packs(bot, updatedAt DESC)",
		} {
			if _, err := tx.Exec("CREATE INDEX IF NOT EXISTS " + index); err != nil {
				return err
			}
		}
		// An older copy of channel_packs_updated only slows down writes.
		if _, err := tx.Exec("DROP INDEX IF EXISTS recent_packs"); err != nil {
			return err
		}
		// Create and fill the search index once. It is absent from v1 databases.
		var indexed bool
		if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE name='pack_search')").Scan(&indexed); err != nil {
			return err
		}
		if !indexed {
			if _, err := tx.Exec(searchSchema); err != nil {
				return err
			}
		}
		rows, err := tx.Query("SELECT key,value FROM settings")
		if err != nil {
			return err
		}
		defer rows.Close()
		saved := config.Patch{}
		for rows.Next() {
			var k, v string
			if err = rows.Scan(&k, &v); err != nil {
				return err
			}
			saved[k] = json.RawMessage(v)
		}
		if err = rows.Err(); err != nil {
			return err
		}
		changed := config.Patch{}
		if string(saved["debugShowPasswords"]) == "true" {
			saved["debugShowPasswords"] = json.RawMessage("false")
			changed["debugShowPasswords"] = saved["debugShowPasswords"]
		}
		d.settings = d.defaults
		if err = saved.Apply(&d.settings, true); err != nil {
			return err
		}
		if err = config.ValidateSettings(d.settings); err != nil {
			return err
		}
		if d.settings.DefaultUsername == "" {
			d.settings.DefaultUsername = config.RandomWirc()
			changed["defaultUsername"], _ = json.Marshal(d.settings.DefaultUsername)
		}
		return saveFields(tx, changed)
	})
}

// markAnnounces classifies the rows of a database from before isAnnounce, so
// that old bot announces do not count, and get archived, as chat.
func markAnnounces(tx *sql.Tx) error {
	rows, err := tx.Query("SELECT id,type,COALESCE(text,''),COALESCE(detectedPacks,'[]') FROM messages WHERE type IN ('privmsg','notice') AND substr(target,1,1) IN ('#','&')")
	if err != nil {
		return err
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var m models.Message
		var packs string
		if err = rows.Scan(&m.ID, &m.Type, &m.Text, &packs); err != nil {
			return err
		}
		if json.Unmarshal([]byte(packs), &m.DetectedPacks); parser.IsXdccAnnounce(m) {
			ids = append(ids, m.ID)
		}
	}
	if err = errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	for _, id := range ids {
		if _, err = tx.Exec("UPDATE messages SET isAnnounce=1 WHERE id=?", id); err != nil {
			return err
		}
	}
	return nil
}

func (d *DB) transaction(fn func(*sql.Tx) error) error {
	tx, err := d.sql.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

func saveFields(tx *sql.Tx, p config.Patch) error {
	for k, v := range p {
		if _, err := tx.Exec("INSERT OR REPLACE INTO settings VALUES(?,?)", k, string(v)); err != nil {
			return err
		}
	}
	return nil
}

func (d *DB) Settings() models.Settings {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.settings
}

func (d *DB) UpdateSettings(p config.Patch) (models.Settings, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	s := d.settings
	delete(p, "hasDefaultNickServPassword")
	if err := p.Apply(&s, true); err != nil {
		return d.settings, err
	}
	if err := config.ValidateSettings(s); err != nil {
		return d.settings, err
	}
	fields, err := config.Fields(s)
	if err != nil {
		return d.settings, err
	}
	err = d.transaction(func(tx *sql.Tx) error { return saveFields(tx, fields) })
	if err == nil {
		d.settings = s
	}
	return d.settings, err
}

func (d *DB) Reset() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	s := d.defaults
	s.DefaultUsername = config.RandomWirc()
	err := d.transaction(func(tx *sql.Tx) error {
		if _, err := tx.Exec("DELETE FROM alerts; DELETE FROM messages; DELETE FROM channel_packs; DELETE FROM xdcc_transfers; DELETE FROM networks; DELETE FROM settings;"); err != nil {
			return err
		}
		name, _ := json.Marshal(s.DefaultUsername)
		return saveFields(tx, config.Patch{"defaultUsername": name})
	})
	if err == nil {
		d.settings = s
		clear(d.sincePrune)
	}
	return err
}

type scanner interface{ Scan(...any) error }

func list[T any](db *sql.DB, read func(scanner) (T, error), query string, args ...any) ([]T, error) {
	rows, err := db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []T{}
	for rows.Next() {
		item, err := read(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, item)
	}
	return result, rows.Err()
}

// Explicit columns also work on upgraded databases where ALTER changed order.
func upsert(table, columns string) string {
	var updates []string
	for _, c := range strings.Split(columns, ",") {
		if c != "id" {
			updates = append(updates, c+"=excluded."+c)
		}
	}
	return "INSERT INTO " + table + " (" + columns + ") VALUES (?" + strings.Repeat(",?", len(updates)) + ") ON CONFLICT(id) DO UPDATE SET " + strings.Join(updates, ",")
}

const networkColumns = "id,name,host,port,tls,rejectUnauthorized,nick,altNick,username,realname,password,saslEnabled,saslUseNickServ,saslUsername,saslPassword,autoJoin,performCommands,autoConnect,createdAt"

// better-sqlite3 binds JS numbers as REAL in columns without type affinity.
// Cast integral values on read, preserving the original v1 tables and records.
const networkSelect = `SELECT id,name,host,port,CAST(tls AS INTEGER),CAST(rejectUnauthorized AS INTEGER),
nick,altNick,username,realname,password,saslEnabled,saslUseNickServ,saslUsername,saslPassword,
autoJoin,performCommands,CAST(autoConnect AS INTEGER),CAST(createdAt AS INTEGER) FROM networks`

var saveNetwork = upsert("networks", networkColumns)

func readNetwork(r scanner) (models.Network, error) {
	var n models.Network
	var join, perform string
	err := r.Scan(&n.ID, &n.Name, &n.Host, &n.Port, &n.TLS, &n.RejectUnauthorized,
		&n.Nick, &n.AltNick, &n.Username, &n.Realname, &n.Password, &n.SASLEnabled,
		&n.SASLUseNickServ, &n.SASLUsername, &n.SASLPassword, &join, &perform, &n.AutoConnect,
		&n.CreatedAt)
	if err == nil {
		err = json.Unmarshal([]byte(join), &n.AutoJoin)
	}
	if err == nil {
		err = json.Unmarshal([]byte(perform), &n.PerformCommands)
	}
	return n, err
}

func (d *DB) Networks() ([]models.Network, error) {
	return list(d.sql, readNetwork, networkSelect)
}

func (d *DB) Network(id string) (models.Network, error) {
	n, err := readNetwork(d.sql.QueryRow(networkSelect+" WHERE id=?", id))
	if errors.Is(err, sql.ErrNoRows) {
		err = errors.New("Unknown network")
	}
	return n, err
}

func (d *DB) SaveNetwork(id string, p config.Patch) (models.Network, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	var n models.Network
	if id != "" {
		var err error
		n, err = d.Network(id)
		if err != nil {
			return n, err
		}
	} else {
		s := d.settings
		n.PublicNetwork = models.PublicNetwork{
			ID: uuid.NewString(), CreatedAt: time.Now().UnixMilli(),
			Nick: cmp.Or(s.DefaultNick, config.RandomWirc()), AltNick: s.DefaultAltNick,
			Username: cmp.Or(s.DefaultUsername, config.RandomWirc()),
			Realname: cmp.Or(s.DefaultRealname, "WebIRC"),
			Port:     6667, AutoJoin: []string{},
		}
		if string(p["tls"]) == "true" {
			n.Port = 6697
		}
		n.PerformCommands = []string{}
	}
	delete(p, "id")
	delete(p, "createdAt")
	if err := p.Apply(&n, false); err != nil {
		return n, err
	}
	if err := config.ValidateNetwork(n); err != nil {
		return n, err
	}
	n.Name = cmp.Or(n.Name, n.Host)
	join, _ := json.Marshal(n.AutoJoin)
	perform, _ := json.Marshal(n.PerformCommands)
	_, err := d.sql.Exec(saveNetwork, n.ID, n.Name, n.Host, n.Port,
		n.TLS, n.RejectUnauthorized, n.Nick, n.AltNick, n.Username, n.Realname,
		n.Password, n.SASLEnabled, n.SASLUseNickServ, n.SASLUsername, n.SASLPassword, string(join),
		string(perform), n.AutoConnect, n.CreatedAt)
	return n, err
}

func (d *DB) DeleteNetwork(id string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	_, err := d.sql.Exec("DELETE FROM networks WHERE id=?", id)
	return err
}
