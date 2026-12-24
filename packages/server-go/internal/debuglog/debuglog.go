// Package debuglog writes opt-in, size-limited diagnostic traces, one dated file per case.
package debuglog

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ergochat/irc-go/ircmsg"

	"webircchat/internal/parser"
)

const DefaultMaxBytes int64 = 5 << 20
const stopped = "Debug trace log stopped ("
const limitFooter = stopped + "auto-off: 5 MB size limit reached)"

// caseFile excludes renamed copies such as debug-modek.txt.
var caseFile = regexp.MustCompile(`^debug-\d{4}-\d\d-\d\d_\d{6}(?:_\d+)?\.txt$`)

var footerBytes = len(entry("DEBUG", "", limitFooter))

type Logger struct {
	enabled   atomic.Bool
	dir       string
	path      string // current or most recent case
	maxBytes  int64
	onLimit   func()
	mu        sync.Mutex
	file      *os.File
	size      int64
	callbacks sync.WaitGroup
	notify    bool
	// Secrets masks known credentials in file names and errors outside IRC. Set before use.
	Secrets func(network string) []string
}

func New(dir string, maxBytes int64, onLimit func()) *Logger {
	if maxBytes <= 0 {
		maxBytes = DefaultMaxBytes
	}
	return &Logger{dir: dir, maxBytes: maxBytes, onLimit: onLimit}
}

func (l *Logger) Enabled() bool { return l != nil && l.enabled.Load() }

// Path returns the current or most recent case file, or "" before the first.
func (l *Logger) Path() string {
	if l == nil {
		return ""
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.path
}

var singleLine = strings.NewReplacer("\r", " ", "\n", " ")

func entry(category, network, message string) string {
	if network != "" {
		network = "[" + network + "] "
	}
	return singleLine.Replace(fmt.Sprintf("[%s] [%-8s] %s%s", time.Now().Format("2006-01-02 15:04:05.000"), category, network, message)) + "\n"
}

func (l *Logger) write(line string) error {
	n, err := l.file.WriteString(line)
	l.size += int64(n)
	return err
}

func (l *Logger) stop(message string) error {
	l.enabled.Store(false)
	line := entry("DEBUG", "", message)
	var err error
	if l.size+int64(len(line)) <= l.maxBytes {
		err = l.write(line)
	}
	err = errors.Join(err, l.file.Close())
	l.file = nil
	return err
}

func (l *Logger) SetEnabled(on bool, reason string) error {
	l.mu.Lock()
	defer l.unlock()
	if on == l.Enabled() {
		return nil
	}
	if on {
		if reason == "" {
			reason = "limit 5 MB"
		}
		return l.create("Debug trace log started (" + reason + ")")
	}
	if reason == "" {
		reason = "manual off"
	}
	return l.stop(stopped + reason + ")")
}

// Resume continues the unfinished case after a server restart. It starts a new
// one if that file was moved away.
func (l *Logger) Resume() error {
	l.mu.Lock()
	defer l.unlock()
	if l.Enabled() {
		return nil
	}
	const message = "Debug trace log resumed after server start"
	path, err := l.unfinished()
	if err != nil {
		return err
	}
	if path == "" {
		return l.create(message)
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		return err
	}
	return l.begin(f, message)
}

// unfinished finds the newest case if it has no final "stopped" line.
func (l *Logger) unfinished() (string, error) {
	entries, err := os.ReadDir(l.dir)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	var newest os.FileInfo
	for _, e := range entries {
		if !e.Type().IsRegular() || !caseFile.MatchString(e.Name()) {
			continue
		}
		if info, err := e.Info(); err == nil && (newest == nil || info.ModTime().After(newest.ModTime())) {
			newest = info
		}
	}
	if newest == nil {
		return "", nil
	}
	path := filepath.Join(l.dir, newest.Name())
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	tail := make([]byte, min(newest.Size(), 256))
	if _, err = f.ReadAt(tail, newest.Size()-int64(len(tail))); err != nil && err != io.EOF {
		return "", err
	}
	last := strings.TrimSuffix(string(tail), "\n")
	last = last[strings.LastIndexByte(last, '\n')+1:]
	if strings.Contains(last, "[DEBUG   ] "+stopped) {
		return "", nil
	}
	return path, nil
}

// create starts a case in a new file and never touches an existing one.
func (l *Logger) create(message string) error {
	if err := os.MkdirAll(l.dir, 0755); err != nil {
		return err
	}
	base := filepath.Join(l.dir, "debug-"+time.Now().Format("2006-01-02_150405"))
	path := base + ".txt"
	for n := 2; ; n++ {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY|os.O_APPEND, 0600)
		if err == nil {
			return l.begin(f, message)
		}
		if !errors.Is(err, os.ErrExist) {
			return err
		}
		path = fmt.Sprintf("%s_%d.txt", base, n) // Toggled twice within a second.
	}
}

func (l *Logger) begin(f *os.File, message string) error {
	info, err := f.Stat()
	if err != nil {
		f.Close()
		return err
	}
	l.size = info.Size()
	l.file, l.path = f, f.Name()
	banner := entry("DEBUG", "", message)
	if l.full(banner) {
		return l.limit()
	}
	if err = l.write(banner); err != nil {
		f.Close()
		l.file = nil
		return err
	}
	l.enabled.Store(true)
	return nil
}

// Reserve space for the final line, including on manual shutdown.
func (l *Logger) full(line string) bool {
	return l.size+int64(len(line)+footerBytes) >= l.maxBytes
}

func (l *Logger) limit() error {
	l.notify = l.onLimit != nil
	return l.stop(limitFooter)
}

// Callbacks may need locks held by the caller. Schedule them only after
// unlocking and wait for them before the server closes its database.
func (l *Logger) unlock() {
	notify := l.notify
	l.notify = false
	if notify {
		l.callbacks.Add(1)
	}
	l.mu.Unlock()
	if notify {
		go func() { defer l.callbacks.Done(); l.onLimit() }()
	}
}

func (l *Logger) Close() error {
	l.mu.Lock()
	var err error
	if l.Enabled() {
		err = l.stop("Debug trace log paused (server shutting down)")
	}
	l.mu.Unlock()
	l.callbacks.Wait()
	return err
}

func (l *Logger) Log(category, network, format string, args ...any) {
	if !l.Enabled() {
		return
	}
	message := fmt.Sprintf(format, args...)
	if l.Secrets != nil && (category == "DCC" || category == "QUEUE") {
		message = parser.MaskNickServReply(message, l.Secrets(network))
	}
	line := entry(category, network, message)
	l.mu.Lock()
	defer l.unlock()
	if !l.Enabled() {
		return
	}
	if l.full(line) {
		l.limit()
		return
	}
	l.write(line)
}

// ScrubIRC strips credentials independently of the in-memory chat overlay.
func ScrubIRC(line string, secrets []string) string {
	m, err := ircmsg.ParseLine(line)
	if err != nil {
		return "[invalid IRC line]"
	}
	p := m.Params
	switch m.Command {
	case "PASS":
		return "PASS ********"
	case "AUTHENTICATE":
		if len(p) != 1 || (p[0] != "+" && p[0] != "PLAIN" && p[0] != "EXTERNAL") {
			return "AUTHENTICATE ********"
		}
	case "OPER":
		if len(p) == 0 {
			return "OPER ********"
		}
		line = "OPER " + p[0] + " ********"
	case "PRIVMSG", "NOTICE":
		if len(p) >= 2 {
			// Rebuild without tags or extra parameters, including malformed commands.
			prefix := ""
			if m.Source != "" {
				prefix = ":" + m.Nick() + " "
			}
			payload := strings.Join(p[1:], " ")
			for target := range strings.SplitSeq(p[0], ",") {
				nick, _, _ := strings.Cut(target, "@")
				if strings.EqualFold(nick, "NickServ") || strings.EqualFold(nick, "NS") {
					masked := parser.MaskNickServCommand(payload)
					// Other services support additional credential verbs (e.g. GHOST).
					if masked == payload && strings.ContainsAny(payload, " \t") {
						masked = "********"
					}
					payload = masked
				}
			}
			line = prefix + m.Command + " " + p[0] + " :" + payload
		}
	}
	for _, secret := range secrets {
		if len(secret) >= 4 {
			line = strings.ReplaceAll(line, secret, "********")
		}
	}
	return parser.MaskNickServReply(line, nil)
}
