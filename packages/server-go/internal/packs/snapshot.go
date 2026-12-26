package packs

import (
	"bufio"
	"compress/gzip"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"time"
	"unique"
)

// FileName is the snapshot in the config directory.
//
// It is a gzip stream, whose checksum reveals damage, of the following. Numbers
// are varints, and strings have their length in front.
//
//	magic
//	number of groups, then for each: network ID, channel, bot
//	number of packs, then for each: group, pack number and updatedAt as the
//	difference from the previous pack, size, filename
//
// Change the last byte of magic with the format.
const FileName = "packs.bin.gz"

const (
	magic     = "WIRCPACK\x01"
	maxString = 1 << 20
	bufferLen = 1 << 16
)

// Open loads the snapshot in dir. The index is always usable. If the error is not
// nil, the index is empty, and the next Save replaces the file. Limit is the
// maximum number of packs, or zero for no limit.
func Open(dir string, limit int) (*Index, error) {
	path := filepath.Join(dir, FileName)
	x := newIndex(path, limit)
	// A crash can leave an unfinished snapshot behind.
	err := os.Remove(path + ".tmp")
	if errors.Is(err, fs.ErrNotExist) {
		err = nil
	}
	if err == nil {
		err = x.load()
	}
	if err != nil {
		x = newIndex(path, limit)
		x.generation = 1 // Differs from saved.
		return x, err
	}
	x.saved = x.generation
	x.evict()
	return x, nil
}

func (x *Index) load() error {
	f, err := os.Open(x.path)
	if err != nil {
		return err
	}
	defer f.Close()
	z, err := gzip.NewReader(bufio.NewReaderSize(f, bufferLen))
	if err != nil {
		return err
	}
	r := decoder{Reader: bufio.NewReaderSize(z, bufferLen)}
	header := make([]byte, len(magic))
	if _, err = io.ReadFull(r, header); err != nil {
		return err
	}
	if string(header) != magic {
		return errors.New("unknown format")
	}
	// Do not trust the counts before the checksum at the end.
	count := r.uvarint()
	groups := make([]groupKey, 0, min(count, 1<<16))
	for range count {
		if groups = append(groups, groupKey{r.string(), r.string(), r.string()}); r.err != nil {
			return r.err
		}
	}
	// Create groups with their first pack, because some may be empty.
	const unused = ^uint32(0)
	ids := slices.Repeat([]uint32{unused}, len(groups))
	count = r.uvarint()
	x.packs = make([]pack, 0, min(count, 1<<20))
	var number, updatedAt int64
	for range count {
		g := r.uvarint()
		number += r.varint()
		updatedAt += r.varint()
		size, name := unique.Make(r.string()), r.string()
		if r.err != nil {
			return r.err
		}
		if g >= uint64(len(groups)) {
			return errors.New("invalid group")
		}
		if ids[g] == unused {
			ids[g] = x.groupID(groups[g].network, groups[g].channel, groups[g].bot)
		}
		if _, exists := x.groups[ids[g]].slots[int(number)]; exists {
			return errors.New("duplicate pack")
		}
		x.add(pack{text: text(name), size: size, updatedAt: updatedAt, number: int(number), group: ids[g]})
	}
	// Reading to the end verifies the checksum.
	if extra, err := io.Copy(io.Discard, r); err != nil {
		return err
	} else if extra > 0 {
		return errors.New("unexpected data at the end")
	}
	return r.err
}

// decoder keeps the first error and returns zero values after it.
type decoder struct {
	*bufio.Reader
	err error
	buf []byte
}

func (r *decoder) uvarint() (v uint64) {
	if r.err == nil {
		v, r.err = binary.ReadUvarint(r)
	}
	return v
}

func (r *decoder) varint() (v int64) {
	if r.err == nil {
		v, r.err = binary.ReadVarint(r)
	}
	return v
}

func (r *decoder) string() string {
	n := r.uvarint()
	if r.err == nil && n > maxString {
		r.err = errors.New("string too long")
	}
	if r.err != nil {
		return ""
	}
	r.buf = slices.Grow(r.buf[:0], int(n))[:n]
	_, r.err = io.ReadFull(r, r.buf)
	return string(r.buf)
}

// Save writes a snapshot unless the file is up to date. Searches and updates
// wait only while it copies the list of packs, not for compression or the disk.
func (x *Index) Save() error {
	x.saving.Lock()
	defer x.saving.Unlock()
	start := time.Now()
	x.mu.RLock()
	generation := x.generation
	if generation == x.saved {
		x.mu.RUnlock()
		return nil
	}
	packs, groups := slices.Clone(x.packs), slices.Clone(x.groups)
	x.mu.RUnlock()
	size, err := write(x.path, func(w io.Writer) error { return encode(w, packs, groups) })
	if err != nil {
		return fmt.Errorf("save pack index: %w", err)
	}
	x.saved = generation
	slog.Info("Pack index saved", "packs", len(packs), "sizeKB", size>>10, "elapsed", time.Since(start).Round(time.Millisecond))
	return nil
}

func encode(w io.Writer, packs []pack, groups []group) error {
	buf := []byte(magic)
	text := func(s string) {
		buf = binary.AppendUvarint(buf, uint64(len(s)))
		buf = append(buf, s...)
	}
	flush := func(limit int) error {
		if len(buf) < limit {
			return nil
		}
		_, err := w.Write(buf)
		buf = buf[:0]
		return err
	}
	buf = binary.AppendUvarint(buf, uint64(len(groups)))
	for _, g := range groups {
		text(g.network)
		text(g.channel)
		text(g.bot)
		if err := flush(bufferLen); err != nil {
			return err
		}
	}
	buf = binary.AppendUvarint(buf, uint64(len(packs)))
	var previous pack
	for _, p := range packs {
		buf = binary.AppendUvarint(buf, uint64(p.group))
		buf = binary.AppendVarint(buf, int64(p.number-previous.number))
		buf = binary.AppendVarint(buf, p.updatedAt-previous.updatedAt)
		text(p.size.Value())
		text(p.name())
		if err := flush(bufferLen); err != nil {
			return err
		}
		previous = p
	}
	return flush(0)
}

// write replaces the file atomically and returns its size.
func write(path string, encode func(io.Writer) error) (size int64, err error) {
	temporary := path + ".tmp"
	f, err := os.Create(temporary)
	if err != nil {
		return 0, err
	}
	defer func() {
		if err != nil {
			f.Close()
			os.Remove(temporary)
		}
	}()
	buffer := bufio.NewWriterSize(f, bufferLen)
	z, err := gzip.NewWriterLevel(buffer, gzip.BestSpeed)
	if err != nil {
		return 0, err
	}
	for _, step := range []func() error{func() error { return encode(z) }, z.Close, buffer.Flush, f.Sync} {
		if err = step(); err != nil {
			return 0, err
		}
	}
	info, err := f.Stat()
	if err != nil {
		return 0, err
	}
	if err = f.Close(); err != nil {
		return 0, err
	}
	if err = os.Rename(temporary, path); err != nil {
		return 0, err
	}
	// The new name must survive a power cut too. Some file systems refuse to sync
	// a directory, and the file is complete either way.
	if dir, err := os.Open(filepath.Dir(path)); err == nil {
		dir.Sync()
		dir.Close()
	}
	return info.Size(), nil
}

// Reset removes all packs and the snapshot.
func (x *Index) Reset() error {
	x.saving.Lock()
	defer x.saving.Unlock()
	x.mu.Lock()
	empty := newIndex(x.path, x.max)
	x.packs, x.groups, x.free, x.groupIDs, x.bots = nil, nil, nil, empty.groupIDs, empty.bots
	x.generation++
	generation := x.generation
	x.mu.Unlock()
	if err := os.Remove(x.path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	x.saved = generation
	return nil
}
