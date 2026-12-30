package irc

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"

	"webircchat/internal/db"
	"webircchat/internal/fsutil"
	"webircchat/internal/models"
	"webircchat/internal/parser"
)

const (
	allMessages   = math.MaxInt64
	clearedNotice = "Chat cleared"
	logTime       = "2006-01-02 15:04:05"
)

// Colors, hex colors and the remaining control characters, including C1.
var formatting = regexp.MustCompile(`\x03\d{0,2}(?:,\d{1,2})?|\x04(?:[\da-fA-F]{6}(?:,[\da-fA-F]{6})?)?|[\x00-\x1f\x7f-\x{9f}]`)

func plain(text string) string {
	return formatting.ReplaceAllString(strings.ToValidUTF8(text, "\uFFFD"), "")
}

// Export writes a buffer's saved history to a new text file.
func (s *Store) Export(id, target string) (models.ChatlogExport, error) {
	var result models.ChatlogExport
	err := s.batch.Exclusive(func() (err error) {
		result, err = s.export(id, target, allMessages, "")
		return err
	})
	return result, err
}

// Clear deletes a buffer's history but stays in the channel. A nil export
// follows the setting. If the export fails, nothing is deleted.
func (s *Store) Clear(id, target string, export *bool) (models.ClearResult, error) {
	result := models.ClearResult{ChatlogExport: models.ChatlogExport{OK: true}}
	if export == nil {
		enabled := s.db.Settings().ChatlogAutoExportOnClear
		export = &enabled
	}
	// Pending messages are saved first and new ones wait, so that every deleted
	// message is in the export and none reappears after the delete.
	err := s.batch.Exclusive(func() (err error) {
		if *export {
			if result.ChatlogExport, err = s.export(id, target, allMessages, ""); err != nil {
				return err
			}
			result.Exported = result.Filename != ""
		}
		if err = s.MarkRead(id, target); err != nil {
			return err
		}
		if err = s.db.ClearMessages(id, target); err != nil {
			return err
		}
		s.mu.Lock()
		if n := s.networks[id]; n != nil {
			delete(n.searches, strings.ToLower(target))
		}
		s.mu.Unlock()
		s.push("cleared", map[string]string{"networkId": id, "target": target})
		text := clearedNotice
		if result.Exported {
			text += fmt.Sprintf(" (exported %s to %s)", count(result.MessageCount), result.Filename)
		}
		// Bypass Log, which would count the notice after this lock is released.
		notice, err := s.db.Message(models.Message{NetworkID: id, Target: target, Type: "system", Text: text, Timestamp: time.Now().UnixMilli()})
		if err != nil {
			return err
		}
		s.push("message", notice)
		return nil
	})
	return result, err
}

func count(messages int) string {
	if messages == 1 {
		return "1 message"
	}
	return fmt.Sprintf("%d messages", messages)
}

// Sweep deletes messages older than the retention setting, archiving them
// first if enabled. A buffer that cannot be archived keeps its messages.
func (s *Store) Sweep(ctx context.Context, now time.Time) error {
	settings := s.db.Settings()
	days := settings.ChatRetentionDays
	if days <= 0 {
		return nil
	}
	cutoff := now.Add(-time.Duration(days) * 24 * time.Hour)
	buffers, err := s.db.BuffersBefore(cutoff.UnixMilli())
	if err != nil {
		return err
	}
	var failures []error
	for _, b := range buffers {
		if ctx.Err() != nil {
			break
		}
		if err := s.expire(b, cutoff.UnixMilli()); err != nil {
			failures = append(failures, fmt.Errorf("%s: %w", b.Target, err))
		}
	}
	if settings.ChatRetentionIncludeArchives && s.ChatlogDir != "" {
		failures = append(failures, s.sweepArchives(ctx, cutoff))
	}
	return errors.Join(failures...)
}

func (s *Store) expire(b db.Buffer, cutoff int64) error {
	return s.batch.Exclusive(func() error {
		if s.db.Settings().ChatlogAutoExportOnClear {
			result, err := s.export(b.NetworkID, b.Target, cutoff, "_archive")
			if err != nil {
				return err
			}
			if result.Filename != "" {
				slog.Info("Archived old messages", "count", result.MessageCount, "file", result.Filename)
			}
		}
		if err := s.db.DeleteMessagesBefore(b.NetworkID, b.Target, cutoff); err != nil {
			return err
		}
		s.dropUnread(b.NetworkID, b.Target, cutoff)
		return nil
	})
}

// export writes the messages older than cutoff. Call it through Exclusive.
func (s *Store) export(id, target string, cutoff int64, suffix string) (models.ChatlogExport, error) {
	result := models.ChatlogExport{OK: true}
	network, err := s.db.Network(id)
	if err != nil {
		return models.ChatlogExport{}, err
	}
	messages, err := s.db.MessagesBefore(id, target, cutoff)
	if err != nil {
		return models.ChatlogExport{}, err
	}
	if isChannel(target) && s.db.Settings().ChatlogExcludeAnnounces {
		messages = slices.DeleteFunc(messages, parser.IsXdccAnnounce)
	}
	// Custom-filtered messages never reach the disk, not even here.
	messages = slices.DeleteFunc(messages, func(m models.Message) bool { return m.IsFiltered })
	// The notice left by an earlier clear is not worth a file of its own.
	if !slices.ContainsFunc(messages, func(m models.Message) bool { return !isClearedNotice(m) }) {
		return result, nil
	}
	now := time.Now()
	secrets := s.db.NickServSecrets(id)
	var text strings.Builder
	fmt.Fprintf(&text, "# WebIRCChat chatlog — %s / %s (exported %s)\n", plain(network.Name), plain(target), now.Format(logTime))
	for _, m := range messages {
		text.WriteString(chatlogLine(m, secrets))
	}
	name := fmt.Sprintf("%s_%s_%s%s.txt", now.Format("2006-01-02_15-04-05"), safeName(network.Name, "network"), safeName(target, "chat"), suffix)
	if result.Path, err = writeChatlog(s.ChatlogDir, name, text.String()); err != nil {
		return models.ChatlogExport{}, fmt.Errorf("cannot export chatlog: %w", err)
	}
	result.Filename, result.MessageCount = filepath.Base(result.Path), len(messages)
	return result, nil
}

func isClearedNotice(m models.Message) bool {
	return m.Type == "system" && m.FromNick == "" && (m.Text == clearedNotice || strings.HasPrefix(m.Text, clearedNotice+" (exported "))
}

func chatlogLine(m models.Message, secrets []string) string {
	nick, text := plain(m.FromNick), plain(m.Text)
	// Mask again without formatting codes, which can hide a credential from the
	// masks applied to the stored text.
	service := strings.EqualFold(nick, nickServ)
	if service || strings.EqualFold(m.Target, nickServ) {
		if !service {
			text = parser.MaskNickServCommand(text)
		}
		text = parser.MaskNickServReply(text, secrets)
	}
	var line string
	switch m.Type {
	case "privmsg":
		line = "<" + nick + "> " + text
	case "action":
		line = "* " + nick + " " + text
	case "notice":
		line = "-" + cmp.Or(nick, "server") + "- " + text
	default:
		// The text of these events alone does not say what happened.
		switch {
		case m.Type == "nick":
			text = "now known as " + text
		case m.Type == "topic":
			text = "topic: " + text
		case m.Type == "part" || m.Type == "quit":
			if text == "" || text == m.Type {
				text = m.Type
			} else {
				text = m.Type + " (" + text + ")"
			}
		}
		if nick != "" {
			text = nick + ": " + text
		}
		line = "--- " + text
	}
	return "[" + time.UnixMilli(m.Timestamp).Format(logTime) + "] " + line + "\n"
}

// safeName keeps a readable name that is valid on common file systems.
func safeName(name, fallback string) string {
	var b strings.Builder
	for _, r := range strings.ToValidUTF8(name, "_") {
		if !unicode.IsLetter(r) && !unicode.IsMark(r) && !unicode.IsDigit(r) && !strings.ContainsRune("#+-.", r) {
			r = '_'
		}
		if r == '_' && strings.HasSuffix(b.String(), "_") {
			continue
		}
		// Two names, the date and a suffix must fit in 255 bytes.
		if b.Len()+len(string(r)) > 80 {
			break
		}
		b.WriteRune(r)
	}
	if name = strings.Trim(b.String(), "._"); name == "" {
		return fallback
	}
	return name
}

// writeChatlog publishes a complete file under a free name. It syncs first
// because the caller may delete the messages afterwards.
func writeChatlog(dir, name, text string) (path string, err error) {
	if dir == "" {
		return "", errors.New("CHATLOG_DIR is not set")
	}
	if err = os.MkdirAll(dir, 0777); err != nil {
		return "", err
	}
	temp := filepath.Join(dir, ".chatlog-"+uuid.NewString()+".tmp")
	defer func() {
		if err != nil {
			os.Remove(temp)
		}
	}()
	// The umask decides the final mode, as for downloads.
	f, err := os.OpenFile(temp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0666)
	if err != nil {
		return "", err
	}
	_, err = f.WriteString(text)
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		return "", err
	}
	return fsutil.Publish(context.Background(), temp, dir, name)
}
