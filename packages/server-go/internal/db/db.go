package db

import (
	"cmp"
	"context"
	"database/sql"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	_ "modernc.org/sqlite"
	"webircchat/internal/config"
	"webircchat/internal/models"
	"webircchat/internal/packs"
	"webircchat/internal/parser"
)

//go:embed schema.sql
var schema string

type DB struct {
	// sql is the only connection that writes.
	sql *sql.DB
	// Reads never wait for the writer.
	reader       *sql.DB
	checkpointer *sql.DB
	path         string
	packs        *packs.Index
	noise        *noise
	// lastID is the highest ID of a saved message. Conversation and noise share
	// one sequence, because clients sort and page by ID. It changes only under
	// mu, once the message can be read.
	lastID atomic.Int64
	// rescheduled receives after settings change.
	rescheduled chan struct{}
	// removed holds channels that the user left and whose packs are gone. leftMu
	// also covers their deletion from left_channels.
	leftMu  sync.Mutex
	removed map[Buffer]bool
	// UntrackedLeft is set once, when the database predates left_channels.
	UntrackedLeft bool
	// Serialize read-modify-write operations and advance pruning only on commit.
	mu       sync.Mutex
	settings atomic.Pointer[models.Settings] // read without waiting for a write
	defaults models.Settings
	history  int
	// sincePrune counts the conversation added to each buffer since it was last
	// pruned.
	sincePrune map[Buffer]int
	// pruning serializes reading, archiving and deleting expired rows. Always
	// take it before mu.
	pruning sync.Mutex
	// OnPrune runs before rows beyond the history limit are deleted. An error
	// keeps them until the buffer is pruned again. It also runs after noise beyond
	// its limit is gone. It runs without a transaction but must not save or prune
	// messages. Set it before use.
	OnPrune func(Pruned) error
}

func Open(c config.Config) (*DB, error) {
	if err := os.MkdirAll(c.ConfigDir, 0755); err != nil {
		return nil, err
	}
	path := filepath.Join(c.ConfigDir, "webircchat.db")
	index, loadErr := packs.Open(c.ConfigDir, c.MaxPacks)
	if loadErr != nil {
		readAhead(path)
	}
	// A transaction that reads first would fail instead of wait if the
	// checkpointer holds the write lock, so take the lock at the start.
	conn, err := sql.Open("sqlite", path+"?_txlock=immediate")
	if err != nil {
		return nil, err
	}
	// v1 uses one connection. Keep its connection-local PRAGMAs on all queries.
	conn.SetMaxOpenConns(1)
	d := &DB{sql: conn, path: path, packs: index, defaults: c.Defaults, history: c.History, sincePrune: map[Buffer]int{},
		rescheduled: make(chan struct{}, 1), removed: map[Buffer]bool{}}
	moved := false
	if _, err = conn.Exec(fmt.Sprintf("PRAGMA cache_size=%d; PRAGMA wal_autocheckpoint=%d", -1024*writerCache(c.DBCacheMB), autoCheckpoint)); err == nil {
		err = d.initialize()
	}
	var networks []string
	if err == nil {
		networks, err = list(conn, func(r scanner) (id string, err error) { err = r.Scan(&id); return id, err }, "SELECT id FROM networks")
	}
	if err == nil {
		d.noise = newNoise(min(c.History, maxNoise), networks)
		moved, err = d.loadPacks(loadErr, networks)
	}
	if err != nil {
		d.close()
		return nil, err
	}
	if err = d.compact(moved); err != nil {
		slog.Warn("Cannot compact the database", "error", err)
	}
	for _, pool := range []struct {
		db    **sql.DB
		query string
		size  int
	}{
		{&d.reader, "?_pragma=query_only(1)&_pragma=busy_timeout(5000)&_pragma=temp_store(2)&_pragma=cache_size(-8000)", 4},
		// The timeout limits how long a RESTART can hold up the writer.
		{&d.checkpointer, "?_pragma=busy_timeout(250)&_pragma=synchronous(1)", 1},
	} {
		if *pool.db, err = sql.Open("sqlite", path+pool.query); err != nil {
			d.close()
			return nil, err
		}
		(*pool.db).SetMaxOpenConns(pool.size)
		(*pool.db).SetMaxIdleConns(pool.size)
	}
	return d, nil
}

const (
	defaultCacheMB = 16
	maxCacheMB     = 256
)

// writerCache returns the page cache of the writer in MB.
func writerCache(configured int) int { return max(defaultCacheMB, min(configured, maxCacheMB)) }

// Close saves the pack index and closes the database.
func (d *DB) Close() error { return errors.Join(d.SavePacks(), d.close()) }

// close ends with the writer, whose last connection checkpoints the WAL.
func (d *DB) close() error {
	var failures []error
	for _, pool := range []*sql.DB{d.reader, d.checkpointer, d.sql} {
		if pool != nil {
			failures = append(failures, pool.Close())
		}
	}
	return errors.Join(failures...)
}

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
		// Versions up to v1.2.19 stored announces and channel events. They create
		// this index at every start, so it also tells when one of them ran again.
		var noisy bool
		if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE name='messages_prune')").Scan(&noisy); err != nil {
			return err
		}
		for _, m := range []struct{ table, column, kind string }{
			{"xdcc_transfers", "autoResume", "INTEGER"}, {"xdcc_transfers", "fileComplete", "INTEGER"},
			{"networks", "saslEnabled", "INTEGER"}, {"networks", "saslUseNickServ", "INTEGER"},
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
				noisy = true
				if err := markAnnounces(tx); err != nil {
					return err
				}
			}
		}
		if noisy {
			if err := deleteNoise(tx); err != nil {
				return err
			}
		}
		if err := d.loadLastID(tx); err != nil {
			return err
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
		s := d.defaults
		if err = saved.Apply(&s, true); err != nil {
			return err
		}
		if v := models.StoredCTCPVersion(s.CTCPVersion); v != s.CTCPVersion {
			s.CTCPVersion = v
			changed["ctcpVersion"], _ = json.Marshal(v)
		}
		if err = config.ValidateSettings(s); err != nil {
			return err
		}
		if s.DefaultUsername == "" {
			s.DefaultUsername = config.RandomWirc()
			changed["defaultUsername"], _ = json.Marshal(s.DefaultUsername)
		}
		d.settings.Store(&s)
		return saveFields(tx, changed)
	})
}

// loadLastID continues after every ID that this database ever gave out. Those of
// noise are not stored, but clients remember them, for example as the last read
// message. Starting from the clock skips them, unless there were more than 64
// messages per millisecond. The IDs stay exact in JavaScript.
func (d *DB) loadLastID(tx *sql.Tx) error {
	var last int64
	err := tx.QueryRow("SELECT seq FROM sqlite_sequence WHERE name='messages'").Scan(&last)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	d.lastID.Store(max(last, time.Now().UnixMilli()<<6))
	return nil
}

// deleteNoise removes the stored announces and channel events, which are only
// kept in memory now, and the index for their separate limit.
func deleteNoise(tx *sql.Tx) error {
	res, err := tx.Exec("DELETE FROM messages WHERE isAnnounce=1 OR type IN ('join','part','quit','nick')")
	if err != nil {
		return err
	}
	if count, _ := res.RowsAffected(); count > 0 {
		slog.Info("Removed old announces and channel events from the database", "count", count)
	}
	_, err = tx.Exec("DROP INDEX IF EXISTS messages_prune")
	return err
}

// markAnnounces classifies the rows of a database from before isAnnounce, so
// that deleteNoise also removes its bot announces.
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

func (d *DB) Settings() models.Settings { return *d.settings.Load() }

func (d *DB) UpdateSettings(p config.Patch) (models.Settings, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	s := d.Settings()
	delete(p, "hasDefaultNickServPassword")
	if err := p.Apply(&s, true); err != nil {
		return d.Settings(), err
	}
	s.CTCPVersion = models.StoredCTCPVersion(s.CTCPVersion) // from a tab that is still open from v1.2
	if err := config.ValidateSettings(s); err != nil {
		return d.Settings(), err
	}
	fields, err := config.Fields(s)
	if err != nil {
		return d.Settings(), err
	}
	err = d.transaction(func(tx *sql.Tx) error { return saveFields(tx, fields) })
	if err == nil {
		d.setSettings(s)
	}
	return d.Settings(), err
}

func (d *DB) setSettings(s models.Settings) {
	d.settings.Store(&s)
	select {
	case d.rescheduled <- struct{}{}:
	default:
	}
}

func (d *DB) Reset() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	s := d.defaults
	s.DefaultUsername = config.RandomWirc()
	err := d.transaction(func(tx *sql.Tx) error {
		if _, err := tx.Exec("DELETE FROM alerts; DELETE FROM messages; DELETE FROM xdcc_transfers; DELETE FROM networks; DELETE FROM settings;"); err != nil {
			return err
		}
		name, _ := json.Marshal(s.DefaultUsername)
		return saveFields(tx, config.Patch{"defaultUsername": name})
	})
	if err != nil {
		return err
	}
	d.setSettings(s)
	clear(d.sincePrune)
	d.noise.reset()
	return d.packs.Reset()
}

type scanner interface{ Scan(...any) error }

func list[T any](db *sql.DB, read func(scanner) (T, error), query string, args ...any) ([]T, error) {
	return listContext(context.Background(), db, read, query, args...)
}

func listContext[T any](ctx context.Context, db *sql.DB, read func(scanner) (T, error), query string, args ...any) ([]T, error) {
	rows, err := db.QueryContext(ctx, query, args...)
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
	return list(d.reader, readNetwork, networkSelect)
}

func (d *DB) Network(id string) (models.Network, error) {
	n, err := readNetwork(d.reader.QueryRow(networkSelect+" WHERE id=?", id))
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
		s := d.Settings()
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
	if err == nil {
		d.noise.addNetwork(n.ID)
	}
	return n, err
}

func (d *DB) DeleteNetwork(id string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	_, err := d.sql.Exec("DELETE FROM networks WHERE id=?", id)
	if err == nil {
		d.noise.removeNetwork(id)
		d.packs.RemoveNetworks(func(network string) bool { return network != id })
	}
	return err
}
