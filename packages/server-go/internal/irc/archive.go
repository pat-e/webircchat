package irc

import (
	"bytes"
	"cmp"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"webircchat/internal/models"
)

const (
	defaultArchiveBytes     = 5 << 20
	defaultArchiveRotations = 10
	defaultArchiveCacheTTL  = 15 * time.Minute
	// Every archive file has its own range of negative message IDs, so an older
	// file sorts before a newer one and all of them before saved messages.
	archiveIDs = 1 << 40
)

// archiveName is the readable name of a target. Names that lose characters get
// a hash, because private chats must never share a file.
func archiveName(target string) string {
	target = strings.ToLower(target)
	name := safeName(target, "chat")
	if name == target {
		return name
	}
	sum := sha256.Sum256([]byte(target))
	return fmt.Sprintf("%s-%x", name, sum[:4])
}

// archiveStem returns the path of a buffer's archives without the extension.
func (s *Store) archiveStem(id, target string) (string, error) {
	if s.ChatlogDir == "" {
		return "", errors.New("CHATLOG_DIR is not set")
	}
	network, err := s.db.Network(id)
	if err != nil {
		return "", err
	}
	networks, err := s.db.Networks()
	if err != nil {
		return "", err
	}
	dir := safeName(network.Name, "network")
	for _, n := range networks {
		older := cmp.Or(cmp.Compare(n.CreatedAt, network.CreatedAt), cmp.Compare(n.ID, id)) < 0
		if older && strings.EqualFold(safeName(n.Name, "network"), dir) {
			// Two networks can have the same name, which defaults to the host.
			dir += "-" + id
			break
		}
	}
	return filepath.Join(s.ChatlogDir, "archive", dir, archiveName(target)), nil
}

func deepArchive(stem string, index int) string { return fmt.Sprintf("%s.%d.gz", stem, index) }

// archive appends pruned messages to the buffer's text archive. After an error
// nothing was archived, so the caller must keep the messages.
func (s *Store) archive(id, target string, messages []models.Message) error {
	if len(messages) == 0 || s.ChatlogDir == "" || !s.db.Settings().ChatlogArchivePruned {
		return nil
	}
	secrets := s.db.NickServSecrets(id)
	var text strings.Builder
	for _, m := range messages {
		if !m.IsAnnounce && !m.IsChannelEvent() && !isClearedNotice(m) {
			text.WriteString(chatlogLine(m, secrets))
		}
	}
	if text.Len() == 0 {
		return nil
	}
	stem, err := s.archiveStem(id, target)
	if err != nil {
		return err
	}
	s.archiveMu.Lock()
	defer s.archiveMu.Unlock()
	size, err := appendArchive(stem+".txt", text.String())
	if err != nil {
		return fmt.Errorf("cannot archive messages: %w", err)
	}
	if size >= s.ArchiveMaxBytes {
		// The messages are safe in the text file. The next append tries again.
		if err = rotateArchive(stem, s.ArchiveMaxRotations); err != nil {
			slog.Error("Cannot rotate chat archive", "file", stem+".txt", "error", err)
		}
	}
	return nil
}

// appendArchive returns the new size. It syncs because the caller deletes the
// messages afterwards, and removes a partial write.
func appendArchive(path, text string) (int64, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0777); err != nil {
		return 0, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0666)
	if err != nil {
		return 0, err
	}
	info, err := f.Stat()
	if err != nil {
		return 0, errors.Join(err, f.Close())
	}
	_, err = f.WriteString(text)
	if err = errors.Join(err, f.Sync()); err != nil {
		err = errors.Join(err, f.Truncate(info.Size()))
	}
	return info.Size() + int64(len(text)), errors.Join(err, f.Close())
}

// rotateArchive compresses the text archive to .1.gz and moves the older files
// up by one. Only a full set loses its oldest file.
func rotateArchive(stem string, rotations int) error {
	temp, err := compressArchive(stem + ".txt")
	if err != nil {
		return err
	}
	defer os.Remove(temp) // It no longer exists after the rename.
	free := 1
	for ; free < rotations; free++ {
		if _, err = os.Stat(deepArchive(stem, free)); errors.Is(err, fs.ErrNotExist) {
			break
		}
	}
	for i := free; i > 1; i-- {
		if err = os.Rename(deepArchive(stem, i-1), deepArchive(stem, i)); err != nil {
			return err
		}
	}
	if err = os.Rename(temp, deepArchive(stem, 1)); err != nil {
		return err
	}
	return os.Remove(stem + ".txt")
}

func compressArchive(path string) (temp string, err error) {
	in, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer in.Close()
	temp = filepath.Join(filepath.Dir(path), ".archive-"+uuid.NewString()+".tmp")
	out, err := os.OpenFile(temp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0666)
	if err != nil {
		return "", err
	}
	z := gzip.NewWriter(out)
	_, err = io.Copy(z, in)
	if err = errors.Join(err, z.Close(), out.Sync(), out.Close()); err != nil {
		os.Remove(temp)
		return "", err
	}
	return temp, nil
}

// ArchiveInfo looks up a buffer's archives without reading them.
func (s *Store) ArchiveInfo(id, target string) (models.ArchiveInfo, error) {
	info := models.ArchiveInfo{DeepArchives: []models.DeepArchive{}}
	stem, err := s.archiveStem(id, target)
	if err != nil {
		return info, err
	}
	s.archiveMu.Lock()
	defer s.archiveMu.Unlock()
	if f, err := os.Stat(stem + ".txt"); err == nil && f.Size() > 0 {
		info.HasTxt, info.TxtBytes = true, f.Size()
	}
	for i := 1; i <= s.ArchiveMaxRotations; i++ {
		if f, err := os.Stat(deepArchive(stem, i)); err == nil {
			info.DeepArchives = append(info.DeepArchives, models.DeepArchive{Index: i, Name: f.Name(), Bytes: f.Size()})
		}
	}
	return info, nil
}

// ArchiveMessages reads a page of the text archive (tier "txt") or of a
// compressed one (tier "gz"). The offset counts lines from the end of the file.
func (s *Store) ArchiveMessages(id, target, tier string, index, offset, limit int) (models.ArchivePage, error) {
	page := models.ArchivePage{Messages: []models.Message{}}
	switch {
	case tier == "txt":
		index = 0
	case tier != "gz":
		return page, errors.New("invalid tier")
	case index < 1 || index > s.ArchiveMaxRotations:
		return page, errors.New("invalid index")
	}
	if offset < 0 || limit < 1 {
		return page, errors.New("invalid page")
	}
	stem, err := s.archiveStem(id, target)
	if err != nil {
		return page, err
	}
	path := stem + ".txt"
	if index > 0 {
		path = deepArchive(stem, index)
	}
	page.Label = filepath.Base(path)
	data, generation, err := s.readArchive(stem, path)
	page.Generation = generation
	if err != nil {
		return page, fmt.Errorf("cannot read %s: %w", page.Label, err)
	}
	if len(data) == 0 {
		return page, nil
	}
	lines := bytes.Split(bytes.TrimSuffix(data, []byte("\n")), []byte("\n"))
	page.TotalLines = len(lines)
	end := max(0, len(lines)-offset)
	start := max(0, end-limit)
	page.HasMore, page.NextOffset = start > 0, len(lines)-start
	var at int64
	for i, line := range lines[start:end] {
		m := parseArchiveLine(strings.TrimSuffix(strings.ToValidUTF8(string(line), "\uFFFD"), "\r"))
		if m.Timestamp == 0 {
			m.Timestamp = at // a line that was edited by hand
		}
		at = m.Timestamp
		m.ID = int64(start+i) - int64(index+1)*archiveIDs
		m.NetworkID, m.Target, m.DetectedPacks = id, target, []models.Pack{}
		page.Messages = append(page.Messages, m)
	}
	return page, nil
}

type archiveEntry struct {
	stem    string
	path    string
	info    fs.FileInfo
	data    []byte
	expires time.Time
}

type archiveCache struct {
	// Serialize page loads so concurrent misses share one disk read. Archive
	// writers only take archiveMu and never wait for decompression.
	mu      sync.Mutex
	entries []archiveEntry // oldest first
	timer   *time.Timer
	closed  bool
}

// UnloadArchive drops the text and compressed files of a single buffer from RAM.
func (s *Store) UnloadArchive(id, target string) error {
	stem, err := s.archiveStem(id, target)
	if err != nil {
		return err
	}
	c := &s.archiveCache
	c.mu.Lock()
	defer c.mu.Unlock()
	c.entries = slices.DeleteFunc(c.entries, func(e archiveEntry) bool { return e.stem == stem })
	c.scheduleExpiry()
	return nil
}

// ClearArchiveCache releases all cached files without changing anything on disk.
func (s *Store) ClearArchiveCache() { s.archiveCache.clear(false) }

func (c *archiveCache) clear(closed bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closed = c.closed || closed
	c.entries = nil
	c.scheduleExpiry()
}

// The caller holds mu. A timer may already be waiting for the lock.
func (c *archiveCache) scheduleExpiry() {
	if len(c.entries) > 0 {
		delay := time.Until(c.entries[0].expires)
		if c.timer == nil {
			c.timer = time.AfterFunc(delay, c.expire)
		} else {
			c.timer.Reset(delay)
		}
	} else if c.timer != nil {
		c.timer.Stop()
		c.timer = nil
	}
}

// A hit moves the entry to the back. When the original deadline arrives,
// recheck the oldest remaining deadline before dropping any data.
func (c *archiveCache) expire() {
	c.mu.Lock()
	defer c.mu.Unlock()
	for len(c.entries) > 0 && !time.Now().Before(c.entries[0].expires) {
		c.entries = slices.Delete(c.entries, 0, 1)
	}
	c.scheduleExpiry()
}

// readArchive returns immutable text, or nothing if the archive does not exist.
func (s *Store) readArchive(stem, path string) ([]byte, int64, error) {
	c := &s.archiveCache
	c.mu.Lock()
	defer c.mu.Unlock()

	s.archiveMu.Lock()
	var generation int64
	// Every rotation creates a new .1.gz.
	if info, err := os.Stat(deepArchive(stem, 1)); err == nil {
		generation = info.ModTime().UnixMicro()
	}
	info, err := os.Stat(path)
	for i, entry := range c.entries {
		if entry.path != path {
			continue
		}
		c.entries = slices.Delete(c.entries, i, i+1)
		now := time.Now()
		if err == nil && now.Before(entry.expires) && entry.info.Size() == info.Size() &&
			entry.info.ModTime().UnixNano() == info.ModTime().UnixNano() && os.SameFile(entry.info, info) {
			s.archiveMu.Unlock()
			entry.expires = now.Add(s.archiveCacheTTL)
			c.entries = append(c.entries, entry)
			return entry.data, generation, nil
		}
		break
	}
	var f *os.File
	if err == nil {
		f, err = os.Open(path)
	}
	s.archiveMu.Unlock()
	if errors.Is(err, fs.ErrNotExist) {
		return nil, generation, nil
	}
	if err != nil {
		return nil, generation, err
	}
	defer f.Close()
	// Leave out lines that are appended while reading.
	var r io.Reader = io.LimitReader(f, info.Size())
	if strings.HasSuffix(path, ".gz") {
		gz, err := gzip.NewReader(r)
		if err != nil {
			return nil, generation, err
		}
		defer gz.Close()
		r = gz
	}
	data, err := io.ReadAll(r)
	if err == nil && !c.closed {
		if len(c.entries) == 2 {
			c.entries = slices.Delete(c.entries, 0, 1)
		}
		c.entries = append(c.entries, archiveEntry{stem, path, info, data, time.Now().Add(s.archiveCacheTTL)})
		if c.timer == nil {
			c.scheduleExpiry()
		}
	}
	return data, generation, err
}

// parseArchiveLine reverses chatlogLine. The text format does not keep the kind
// of every event, so the remaining ones become system messages.
func parseArchiveLine(line string) models.Message {
	m := models.Message{Type: "system", Text: line}
	stamp, text, ok := strings.Cut(strings.TrimPrefix(line, "["), "] ")
	at, err := time.ParseInLocation(logTime, stamp, time.Local)
	if !ok || err != nil {
		return m
	}
	m.Timestamp, m.Text = at.UnixMilli(), text
	// Nicknames contain no spaces.
	split := func(prefix, separator string) (nick, rest string, ok bool) {
		body, found := strings.CutPrefix(text, prefix)
		nick, rest, ok = strings.Cut(body, separator)
		return nick, rest, found && ok && nick != "" && !strings.Contains(nick, " ")
	}
	event, isEvent := strings.CutPrefix(text, "--- ")
	if !isEvent {
		if nick, rest, ok := split("<", "> "); ok {
			m.Type, m.FromNick, m.Text = "privmsg", nick, rest
		} else if nick, rest, ok := split("* ", " "); ok {
			m.Type, m.FromNick, m.Text = "action", nick, rest
		} else if nick, rest, ok := split("-", "- "); ok {
			m.Type, m.FromNick, m.Text = "notice", nick, rest
			if nick == "server" {
				m.FromNick = ""
			}
		}
		return m
	}
	m.Text = event
	if topic, ok := strings.CutPrefix(event, "topic: "); ok {
		m.Type, m.Text = "topic", topic
		return m
	}
	nick, rest, ok := split("--- ", ": ")
	if !ok {
		return m
	}
	kind, detail := "", rest
	if name, ok := strings.CutPrefix(rest, "now known as "); ok {
		kind, detail = "nick", name
	} else if topic, ok := strings.CutPrefix(rest, "topic: "); ok {
		kind, detail = "topic", topic
	} else if rest == "join" || rest == "part" || rest == "quit" {
		kind = rest
	} else {
		for _, k := range []string{"part", "quit"} {
			if reason, ok := strings.CutPrefix(rest, k+" ("); ok && strings.HasSuffix(reason, ")") {
				kind, detail = k, strings.TrimSuffix(reason, ")")
			}
		}
	}
	if kind != "" {
		m.Type, m.FromNick, m.Text = kind, nick, detail
	}
	return m
}

// sweepArchives takes the locks in the same order as readArchive.
func (s *Store) sweepArchives(ctx context.Context, cutoff time.Time) error {
	c := &s.archiveCache
	c.mu.Lock()
	defer c.mu.Unlock()
	defer c.scheduleExpiry()
	s.archiveMu.Lock()
	defer s.archiveMu.Unlock()

	if err := ctx.Err(); err != nil {
		return err
	}
	root := filepath.Join(s.ChatlogDir, "archive")
	networks, err := os.ReadDir(root)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var failures []error
	for _, network := range networks {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !network.IsDir() {
			continue
		}
		dir := filepath.Join(root, network.Name())
		files, err := os.ReadDir(dir)
		if err != nil {
			failures = append(failures, err)
			continue
		}
		remaining := len(files)
		for _, file := range files {
			if err := ctx.Err(); err != nil {
				return err
			}
			path := filepath.Join(dir, file.Name())
			changed, deleted, err := pruneArchive(ctx, path, file, cutoff)
			if err != nil {
				failures = append(failures, err)
				continue
			}
			if changed {
				c.entries = slices.DeleteFunc(c.entries, func(e archiveEntry) bool { return e.path == path })
			}
			if deleted {
				remaining--
			}
		}
		if remaining == 0 {
			if err := os.Remove(dir); err != nil {
				failures = append(failures, err)
			}
		}
	}
	return errors.Join(failures...)
}

func pruneArchive(ctx context.Context, path string, file fs.DirEntry, cutoff time.Time) (changed, deleted bool, err error) {
	txt := strings.HasSuffix(path, ".txt")
	if !txt {
		stem, gz := strings.CutSuffix(file.Name(), ".gz")
		index := filepath.Ext(stem)
		n, err := strconv.ParseUint(strings.TrimPrefix(index, "."), 10, 64)
		if !gz || err != nil || n == 0 {
			return false, false, nil
		}
	}
	info, err := file.Info()
	if err != nil || !info.Mode().IsRegular() {
		return false, false, err
	}
	if info.ModTime().Before(cutoff) {
		return true, true, os.Remove(path)
	}
	if !txt {
		return false, false, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return false, false, err
	}
	kept := data[:0]
	for line := range bytes.SplitAfterSeq(data, []byte("\n")) {
		if err := ctx.Err(); err != nil {
			return false, false, err
		}
		stamp, _, ok := bytes.Cut(line, []byte("] "))
		if ok && bytes.HasPrefix(stamp, []byte("[")) {
			at, err := time.ParseInLocation(logTime, string(stamp[1:]), time.Local)
			if err == nil && at.Before(cutoff) {
				continue
			}
		}
		kept = append(kept, line...)
	}
	if len(kept) == len(data) {
		return false, false, nil
	}
	if len(kept) == 0 {
		return true, true, os.Remove(path)
	}
	temp := filepath.Join(filepath.Dir(path), ".archive-"+uuid.NewString()+".tmp")
	out, err := os.OpenFile(temp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, info.Mode().Perm())
	if err != nil {
		return false, false, err
	}
	defer os.Remove(temp)
	_, err = out.Write(kept)
	if err = errors.Join(err, out.Sync(), out.Close(), ctx.Err()); err != nil {
		return false, false, err
	}
	return true, false, os.Rename(temp, path)
}
