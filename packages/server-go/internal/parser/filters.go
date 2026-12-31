package parser

import (
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"webircchat/internal/models"
)

// Keep this file in line with packages/shared/src/filters.ts.

// minFilterText keeps a stray character from hiding everything.
const minFilterText = 3

// minFilterCommand allows 1-letter IRC commands like !s or !g, which only match at the start of a message.
const minFilterCommand = 2

var filterFormatting = regexp.MustCompile(`\x03\d{0,2}(?:,\d{1,2})?|\x04(?:[\da-fA-F]{6}(?:,[\da-fA-F]{6})?)?|[\x00-\x1f\x7f]`)

// CustomFilters are the compiled rules of custom-filters.txt. Nil has none.
type CustomFilters struct {
	nicks    map[string]bool
	commands []string
	texts    []string
}

func trimRule(s string) string { return strings.Trim(s, " \t") }

func matchCommand(trimmed, cmd string) bool {
	if !strings.HasPrefix(trimmed, cmd) {
		return false
	}
	return len(trimmed) == len(cmd) || trimmed[len(cmd)] == ' '
}

// asciiLower folds a nick, which IRC compares without regard to ASCII case.
func asciiLower(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'A' && r <= 'Z' {
			r += 'a' - 'A'
		}
		return r
	}, s)
}

func filterText(s string) string {
	return strings.ToLower(filterFormatting.ReplaceAllString(s, ""))
}

// ParseCustomFilters reads one literal rule per line. There are no comments.
func ParseCustomFilters(content string) *CustomFilters {
	f := &CustomFilters{nicks: map[string]bool{}}
	content = strings.TrimPrefix(content, "\ufeff")
	for _, line := range strings.FieldsFunc(content, func(r rune) bool { return r == '\n' || r == '\r' }) {
		line = trimRule(line)
		if len(line) >= 5 && strings.EqualFold(line[:5], "nick:") {
			nick := trimRule(line[5:])
			if len(nick) >= 2 && nick[0] == '<' && nick[len(nick)-1] == '>' {
				nick = trimRule(nick[1 : len(nick)-1])
			}
			if nick != "" {
				f.nicks[asciiLower(nick)] = true
			}
			continue
		}
		text := trimRule(filterText(line))
		if strings.HasPrefix(text, "!") {
			if utf8.RuneCountInString(text) >= minFilterCommand && !slices.Contains(f.commands, text) {
				f.commands = append(f.commands, text)
			}
		} else if utf8.RuneCountInString(text) >= minFilterText && !slices.Contains(f.texts, text) {
			f.texts = append(f.texts, text)
		}
	}
	return f
}

// Count is the number of distinct active rules.
func (f *CustomFilters) Count() int {
	if f == nil {
		return 0
	}
	return len(f.nicks) + len(f.commands) + len(f.texts)
}

// Match reports whether a rule hides a channel message. The caller has to
// exclude the user's own messages.
func (f *CustomFilters) Match(m models.Message) bool {
	if f.Count() == 0 || m.IsSearchReply || !strings.HasPrefix(m.Target, "#") && !strings.HasPrefix(m.Target, "&") {
		return false
	}
	if m.Type != "privmsg" && m.Type != "notice" && m.Type != "action" {
		return false
	}
	if f.nicks[asciiLower(m.FromNick)] {
		return true
	}
	if len(f.commands) == 0 && len(f.texts) == 0 {
		return false
	}
	text := filterText(m.Text)
	if len(f.commands) > 0 {
		trimmed := strings.TrimLeft(text, " ")
		if slices.ContainsFunc(f.commands, func(cmd string) bool { return matchCommand(trimmed, cmd) }) {
			return true
		}
	}
	return slices.ContainsFunc(f.texts, func(rule string) bool { return strings.Contains(text, rule) })
}
