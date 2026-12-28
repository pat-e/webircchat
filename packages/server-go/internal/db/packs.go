package db

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"log/slog"
	"os"
	"time"

	"webircchat/internal/models"
	"webircchat/internal/packs"
)

// The pack index lives in memory. These aliases let callers use it through DB.
type (
	SearchOptions = packs.SearchOptions
	ChannelRef    = packs.ChannelRef
	PackFacet     = packs.Facet
)

func (d *DB) Search(q string) ([]models.SearchResult, error) {
	return d.SearchFiltered(context.Background(), SearchOptions{Query: q})
}

// SearchFiltered searches the pack index and adds the host of each network.
func (d *DB) SearchFiltered(ctx context.Context, opts SearchOptions) ([]models.SearchResult, error) {
	found, err := d.packs.Search(ctx, opts)
	if err != nil || len(found) == 0 {
		return found, err
	}
	type row struct{ id, host string }
	networks, err := listContext(ctx, d.reader, func(r scanner) (v row, err error) { err = r.Scan(&v.id, &v.host); return v, err }, "SELECT id,host FROM networks")
	if err != nil {
		return nil, err
	}
	hosts := map[string]string{}
	for _, n := range networks {
		hosts[n.id] = n.host
	}
	results := found[:0]
	for _, r := range found {
		// The network may have been deleted in the meantime.
		if host, ok := hosts[r.NetworkID]; ok {
			r.Host = host
			results = append(results, r)
		}
	}
	return results, nil
}

func (d *DB) PackFacets(ctx context.Context) ([]PackFacet, error) {
	return d.packs.Facets(), ctx.Err()
}

func (d *DB) PackCount() (int, error) { return d.packs.Len(), nil }

// PackInfo returns sql.ErrNoRows for an unknown pack.
func (d *DB) PackInfo(id, bot string, number int) (string, *int64, error) {
	name, size, known := d.packs.Info(id, bot, number)
	if !known {
		return "", nil, sql.ErrNoRows
	}
	return name, size, nil
}

func (d *DB) ChannelBots(id, channel string) ([]string, error) {
	bots := []string{}
	for _, f := range d.packs.Facets() {
		if f.NetworkID == id && packs.Fold(f.Channel) == packs.Fold(channel) {
			bots = append(bots, f.Bot)
		}
	}
	return bots, nil
}

// DropPacks deletes up to limit packs, or moves them to another channel, and
// returns their number.
func (d *DB) DropPacks(f PackFacet, moveTo string, limit int) (int, error) {
	return d.packs.Drop(f, moveTo, limit), nil
}

// PruneBotPacks deletes up to limit packs of a bot, in one channel or in all,
// and returns their number.
func (d *DB) PruneBotPacks(id, bot, channel string, limit int) (int, error) {
	return d.packs.PruneBot(id, bot, channel, limit), nil
}

// RemovePack deletes one pack of a bot and reports whether it was known.
func (d *DB) RemovePack(id, bot string, number int) bool {
	return d.packs.RemovePack(id, bot, number)
}

// pruneOldPacks deletes the packs that were not announced for as long as the
// settings allow.
func (d *DB) pruneOldPacks() {
	days := d.Settings().PackMaxAgeDays
	if days <= 0 {
		return
	}
	if n := d.packs.PruneOlderThan(time.Now().AddDate(0, 0, -days).UnixMilli()); n > 0 {
		slog.Info("Removed packs that are no longer announced", "packs", n, "days", days)
	}
}

// SavePacks writes the pack index to disk if it has changed.
func (d *DB) SavePacks() error {
	d.leftMu.Lock()
	var removed []Buffer
	for b := range d.removed {
		removed = append(removed, b)
	}
	d.leftMu.Unlock()
	err := d.packs.Save()
	if err != nil {
		return err
	}
	for _, b := range removed {
		err = errors.Join(err, d.clearLeft(b, true))
	}
	return err
}

// MarkLeft remembers when the user left a channel, across restarts.
func (d *DB) MarkLeft(id, channel string, at time.Time) error {
	_, err := d.sql.Exec("INSERT INTO left_channels VALUES(?,?,?) ON CONFLICT DO NOTHING", id, channel, at.UnixMilli())
	return err
}

// ClearLeft forgets that a channel was left, because the user is back.
func (d *DB) ClearLeft(id, channel string) error {
	return d.clearLeft(Buffer{id, channel}, false)
}

// ClearLeftOnSave forgets that a channel was left after its packs were removed,
// but not before the next snapshot. After a crash the previous snapshot brings
// the packs back, and then they have to be removed again.
func (d *DB) ClearLeftOnSave(id, channel string) {
	d.leftMu.Lock()
	defer d.leftMu.Unlock()
	d.removed[Buffer{id, channel}] = true
}

func (d *DB) clearLeft(b Buffer, onlyRemoved bool) error {
	d.leftMu.Lock()
	defer d.leftMu.Unlock()
	if onlyRemoved && !d.removed[b] {
		return nil // The user came back while the snapshot was written.
	}
	delete(d.removed, b)
	_, err := d.sql.Exec("DELETE FROM left_channels WHERE networkId=? AND channel=?", b.NetworkID, b.Target)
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

// loadPacks completes the index that packs.Open returned with loadErr, for the
// given networks. It moves the packs of a database from up to v1.2.19 out of
// SQLite and reports whether that left a lot of unused space behind.
func (d *DB) loadPacks(loadErr error, networks []string) (moved bool, err error) {
	var legacy bool
	if err := d.sql.QueryRow("SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE name='channel_packs')").Scan(&legacy); err != nil {
		return false, err
	}
	missing := errors.Is(loadErr, os.ErrNotExist)
	if loadErr != nil && !(missing && (legacy || len(networks) == 0)) {
		slog.Warn("Cannot load the pack index, starting with an empty one", "error", loadErr)
	}
	if legacy {
		if err := d.movePacks(); err != nil {
			// The packs are in memory as far as they could be read. The table stays,
			// and the next start tries again.
			slog.Warn("Cannot move the pack index out of the database yet", "error", err)
		} else {
			moved = true
		}
	}
	// A snapshot from before a crash can have packs of deleted networks.
	known := map[string]bool{}
	for _, id := range networks {
		known[id] = true
	}
	d.packs.RemoveNetworks(func(id string) bool { return known[id] })
	d.pruneOldPacks()
	slog.Info("Pack index loaded", "packs", d.packs.Len())
	return moved, nil
}

// movePacks copies the packs into the index and drops their tables once the
// snapshot is on disk. A snapshot that is already there has newer packs, or the
// same ones if the last start was interrupted, unless an older version ran since.
func (d *DB) movePacks() error {
	start := time.Now()
	slog.Info("Moving the pack index out of the database once")
	rows, err := d.sql.Query(`SELECT COALESCE(networkId,''),COALESCE(channel,''),COALESCE(bot,''),COALESCE(CAST(packNumber AS INTEGER),0),
 COALESCE(filename,''),COALESCE(sizeText,''),COALESCE(CAST(updatedAt AS INTEGER),0) FROM channel_packs ORDER BY id`)
	if err != nil {
		return err
	}
	defer rows.Close()
	batch := make([]packs.Pack, 0, 1000)
	for rows.Next() {
		var p packs.Pack
		if err = rows.Scan(&p.NetworkID, &p.Channel, &p.Bot, &p.PackNumber, &p.Filename, &p.Size, &p.UpdatedAt); err != nil {
			return err
		}
		if batch = append(batch, p); len(batch) == cap(batch) {
			d.packs.Merge(batch)
			batch = batch[:0]
		}
	}
	d.packs.Merge(batch)
	if err = errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	if err = d.packs.Save(); err != nil {
		return err
	}
	err = d.transaction(func(tx *sql.Tx) error {
		// The indexes and triggers go with their tables.
		_, err := tx.Exec("DROP TABLE IF EXISTS pack_search; DROP TABLE IF EXISTS pack_facets; DROP TABLE channel_packs")
		return err
	})
	if err == nil {
		slog.Info("Pack index moved", "packs", d.packs.Len(), "elapsed", time.Since(start).Round(time.Millisecond))
	}
	return err
}

// readAhead reads a file in order, so that the page cache has it. Moving the
// packs from a hard disk takes several times as long otherwise. Call it before
// SQLite opens the file, because closing any descriptor of a database drops all
// POSIX locks that SQLite holds on it in this process.
func readAhead(path string) {
	if f, err := os.Open(path); err == nil {
		io.Copy(io.Discard, f)
		f.Close()
	}
}
