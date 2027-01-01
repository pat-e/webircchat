package parser

import (
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"webircchat/internal/models"
)

type ParsedIrcURL struct {
	Host     string   `json:"host"`
	Port     int      `json:"port"`
	TLS      bool     `json:"tls"`
	Channels []string `json:"channels"`
}

type SmartPaste struct {
	URLs     []ParsedIrcURL `json:"urls"`
	Requests []models.Pack  `json:"requests"`
}

var (
	ircURL = regexp.MustCompile(`(?i)\b(ircs?)://(\[[\da-f:]+\]|[\w.-]+)(?::(\d+))?(?:/([^\s?<>]*))?`)
	nibl   = regexp.MustCompile(`(?i)nibl\.co\.uk/bots/([^/?\s]+)`)
	xdcc   = regexp.MustCompile(`(?i)(?:(?:/msg\s+|!|(?:^|\s))([^\s!/:]{1,128}):?\s+)?\bxdcc\s+(s?(?:send|batch))\s+((?:#?\d+(?:-#?\d+)?)(?:\s*,\s*#?\d+(?:-#?\d+)?)*)`)
)

func decode(s string) string {
	if v, err := url.PathUnescape(s); err == nil && utf8.ValidString(v) {
		return v
	}
	return s
}

func ParseSmartPaste(text, defaultBot string) SmartPaste {
	out := SmartPaste{URLs: []ParsedIrcURL{}, Requests: []models.Pack{}}
	last := defaultBot
	for _, line := range strings.Split(text, "\n") {
		for _, m := range ircURL.FindAllStringSubmatch(line, -1) {
			u := ParsedIrcURL{Host: strings.Trim(m[2], "[]"), TLS: len(m[1]) == 4, Port: 6667, Channels: []string{}}
			if u.TLS {
				u.Port = 6697
			}
			if m[3] != "" {
				u.Port, _ = strconv.Atoi(m[3])
			}
			for _, ch := range strings.Split(decode(m[4]), ",") {
				if ch == "" {
					continue
				}
				if ch[0] != '#' && ch[0] != '&' {
					ch = "#" + ch
				}
				u.Channels = append(u.Channels, ch)
			}
			out.URLs = append(out.URLs, u)
		}
		if m := nibl.FindStringSubmatch(line); m != nil {
			last = decode(m[1])
		}
		for _, m := range xdcc.FindAllStringSubmatch(line, -1) {
			if bot := strings.TrimSuffix(strings.TrimPrefix(m[1], "<"), ">"); bot != "" {
				last = bot
			}
			cmd := strings.ToLower(m[2])
			ssl := cmd == "ssend" || cmd == "sbatch"
			for _, part := range strings.Split(strings.ReplaceAll(m[3], "#", ""), ",") {
				a, b, ok := strings.Cut(strings.TrimSpace(part), "-")
				if !ok {
					b = a
				}
				start, e1 := strconv.Atoi(a)
				end, e2 := strconv.Atoi(b)
				if e1 != nil || e2 != nil || start < 1 || int64(end) > 9007199254740991 || end-start > 1000 {
					continue
				}
				for n := start; n <= end && len(out.Requests) < 1000; n++ {
					out.Requests = append(out.Requests, models.Pack{Bot: last, PackNumber: n, SSL: ssl})
				}
			}
		}
	}
	return out
}

const nickStart = `[a-zA-Z_\[\]\\^{}|\x60~]`

var (
	transferCompleted  = regexp.MustCompile(`(?i)\btransfer\s+(?:completed|succeeded|finished)\b`)
	controls           = regexp.MustCompile(`\x03\d{0,2}(?:,\d{1,2})?|[\x00-\x1f]`)
	packLine           = regexp.MustCompile(`(?i)^[^\w#\[/]*\[?#(\d+)\]?\s+(?:\d+x\s+)?(?:\[\s*([\d.]+\s*[KMGT]?i?B?)\s*\]\s*)?(.+)$`)
	size               = regexp.MustCompile(`(?i)[\[(]\s*([\d.]+\s*[KMGT]i?B?)\s*[\])]`)
	removeFromFilename = []*regexp.Regexp{
		regexp.MustCompile(`(?i)(?:/msg\s+[^\s]+\s+)?xdcc\s+s?(?:send|batch)\s+#?\d+.*$`),
		regexp.MustCompile(`(?i)^\s*(?:\[(?:NEW|PACK|XDCC)\]|New Pack:)\s*`),
		regexp.MustCompile(`\s*(?:::|--|\||-)\s*$`),
		regexp.MustCompile(`(?i)[\[(]\s*[\d.]+\s*[KMGT]i?B?\s*[\])]\s*$`),
	}
	broadcast       = regexp.MustCompile(`(?i)\b(?:total offered|to request a file,? type|packs offered|bandwidth usage|slots? open)\b|^(?:\*+\s*)?(?:for a listing|to stop this listing|to request details|total transferred|current bandwidth|record bandwidth)\b|^SUBS:\s+Found\s+\d+\s+Online\s+Users?\s+With\s+Subscriptions?\s+for\b|^\*{2,}\s+\S.*\s+\*{2,}$`)
	announce        = regexp.MustCompile(`(?i)\bxdcc\s+(?:s?send|s?batch|list|info|stop|queue)\b`)
	broadcastPrefix = regexp.MustCompile(`(?i)^(?:NEW\s+[A-Z0-9_-]{2,16}:|\[(?:NEW|PACK|XDCC|NUKE|NUKED|UNNUKE|UN-NUKE)\])`)
	searchCommand   = regexp.MustCompile(`(?i)^[!@](?:s|search|find|xdcc|pack|packs|list|movies|tv|series|anime|books|music|games|apps)\b`)
	searchCount     = regexp.MustCompile(`(?i)\b(?:found|showing|displaying|top)\s+(\d+)\s+(?:result|match|pack|file|hit)(?:e?s|\(e?s\))?\b`)
	noResults       = regexp.MustCompile(`(?i)\bno\s+(?:packs?|results?|match(?:es)?)\s+found\b`)
	numbered        = regexp.MustCompile(`^\d{1,2}[.)]\s+\S`)
	nickToken       = regexp.MustCompile(`(?:` + nickStart + `|[0-9-])+`)
	prefixNick      = regexp.MustCompile(`^(` + nickStart + `(?:` + nickStart + `|[0-9-])*)[:,]\s`)

	wait = regexp.MustCompile(`(?i)(using this nick|connected|online|wait|try again|cooldown|please wait).{0,45}?(?:at least\s+|for\s+|in\s+)?(\d+)\s*(seconds?|secs?|minutes?|mins?)\b`)
)

func clean(text string) string { return strings.TrimSpace(controls.ReplaceAllString(text, "")) }

var nukedRelease = regexp.MustCompile(`(?i)^(?:(\S{10,})\s+has\s+been\s+NUKED\b|\[?NUKED?\]?:?\s+(\S{10,})(?:\s|$))`)
var unnukedRelease = regexp.MustCompile(`(?i)^(?:(\S{10,})\s+has\s+been\s+UN-?NUKED\b|\[?UN-?NUKED?\]?:?\s+(\S{10,})(?:\s|$))`)

func ParseNukedRelease(text string) string {
	return matchRelease(nukedRelease, clean(text))
}

func isUnnukedAnnounce(cleanText string) bool {
	return matchRelease(unnukedRelease, cleanText) != ""
}

func matchRelease(pattern *regexp.Regexp, text string) string {
	match := pattern.FindStringSubmatch(text)
	if match == nil {
		return ""
	}
	release := match[1]
	if release == "" {
		release = match[2]
	}
	if !strings.ContainsAny(release, "._-") {
		return ""
	}
	return release
}

// The whole line has to match, so that people can talk about removed packs.
// Keep these in line with REMOVAL_RES in packages/shared/src/parser.ts.
var (
	removedPack = []*regexp.Regexp{
		regexp.MustCompile(`(?i)^removed\s+-\s+#(\d+)(?:\s+-\s+\S.*)?$`),
		regexp.MustCompile(`(?i)^removed\s+pack\s+#?(\d+)(?:\s+\[.+\]|\s+(?:-\s+)?\S+\.\w{2,4}|\s+-\s+\S.*\.\w{2,4})?(?:\s+\(files?\s+\w+\))?$`),
		regexp.MustCompile(`(?i)^(?:[^\s:]+:\s+)?\[pack\s+#?(\d+)\]\s+removed(?:\s+\(files?\s+\w+\))?$`),
	}
	removedPacks = regexp.MustCompile(`(?i)^removed\s+-\s+\d+\s+packs?(?:\s+\([^()]*\))?$`)
)

// ParseRemovedPack returns the number of the pack that a bot announces as
// removed, or 0.
func ParseRemovedPack(text string) int { return parseRemovedPack(clean(text)) }

func parseRemovedPack(cleanText string) int {
	for _, re := range removedPack {
		if m := re.FindStringSubmatch(cleanText); m != nil {
			if n, err := strconv.Atoi(m[1]); err == nil {
				return n
			}
		}
	}
	return 0
}

func isRemovalAnnounce(cleanText string) bool {
	return removedPacks.MatchString(cleanText) || parseRemovedPack(cleanText) > 0
}

var (
	missingPack = regexp.MustCompile(`(?i)\binvalid\s+pack(?:\s+(?:number|id))?(?:\s*[:(]?\s*#?\d+\)?)?\s*(?:$|[,.!;(-])|\bno\s+such\s+pack\b|\bpack\b.*\b(?:does\s+not|doesn'?t)\s+exist\b|\bpack\b(?:\s+number)?(?:\s*#?\d+)?(?:\s+(?:was|is))?\s+not\s+found\b`)
	// temporary marks answers that say nothing about whether the pack exists.
	temporary   = regexp.MustCompile(`(?i)\b(?:slots?|busy|full|throttl\w*|banned|time[d-]?\s?out|too\s+many|try\s+(?:again\s+)?later|(?:in|from)\s+(?:the|your|my)\s+(?:\w+\s+)?queue|(?:found|exist)\s+in\s+queue)\b`)
	namedNumber = regexp.MustCompile(`(?i)\bpack(?:\s+number)?\W{0,3}(\d+)\b(\s*-\s*#?\d)?`)
)

// ParseMissingPack reports whether a bot answers that a pack does not exist. The
// number is 0 if the answer does not name the pack.
func ParseMissingPack(text string) (number int, missing bool) {
	text = clean(text)
	if !missingPack.MatchString(text) || temporary.MatchString(text) {
		return 0, false
	}
	// "Pack 1-500" is the range of valid numbers.
	if m := namedNumber.FindStringSubmatch(text); m != nil && m[2] == "" {
		number, _ = strconv.Atoi(m[1])
	}
	return number, true
}

func ParsePackAnnouncements(text, bot string) []models.Pack {
	text = clean(text)
	if isRemovalAnnounce(text) {
		return []models.Pack{}
	}
	if m := packLine.FindStringSubmatch(text); m != nil {
		n, _ := strconv.Atoi(m[1])
		return []models.Pack{{Bot: bot, PackNumber: n, Size: m[2], Filename: m[3]}}
	}
	packs := ParseSmartPaste(text, bot).Requests
	if len(packs) == 1 {
		name := text
		for _, re := range removeFromFilename {
			name = re.ReplaceAllString(name, "")
		}
		name = strings.TrimSpace(name)
		if utf8.RuneCountInString(name) >= 3 {
			packs[0].Filename = name
			if m := size.FindStringSubmatch(text); m != nil {
				packs[0].Size = m[1]
			}
		}
	}
	return packs
}

func IsXdccAnnounce(m models.Message) bool {
	if m.Type != "privmsg" && m.Type != "notice" {
		return false
	}
	if len(m.DetectedPacks) > 0 {
		return true
	}
	text := clean(m.Text)
	return announce.MatchString(text) || broadcast.MatchString(text) || matchRelease(nukedRelease, text) != "" || isUnnukedAnnounce(text) || isRemovalAnnounce(text)
}

func IsSearchCommand(text string) bool { return searchCommand.MatchString(clean(text)) }

func IsBroadcastAnnounce(text string) bool {
	text = clean(text)
	return broadcastPrefix.MatchString(text) || broadcast.MatchString(text) ||
		matchRelease(nukedRelease, text) != "" || isUnnukedAnnounce(text) || isRemovalAnnounce(text)
}

func ParseSearchResultCount(text string) (int, bool) {
	text = clean(text)
	if m := searchCount.FindStringSubmatch(text); m != nil {
		n, err := strconv.Atoi(m[1])
		return n, err == nil
	}
	return 0, noResults.MatchString(text)
}

func IsNumberedSearchResult(text string) bool { return numbered.MatchString(clean(text)) }

// IsTransferCompleted recognizes the notice that a bot sends after a download.
func IsTransferCompleted(text string) bool { return transferCompleted.MatchString(clean(text)) }

func AddressesNick(text, nick string) bool {
	text = clean(text)
	if nick == "" || !strings.Contains(strings.ToLower(text), strings.ToLower(nick)) {
		return false
	}
	for _, token := range nickToken.FindAllString(text, -1) {
		if strings.EqualFold(token, nick) {
			return true
		}
	}
	return false
}

func AddressedPrefixNick(text string) string {
	m := prefixNick.FindStringSubmatch(clean(text))
	if m == nil || strings.EqualFold(m[1], "NEW") || strings.EqualFold(m[1], "SUBS") {
		return ""
	}
	return m[1]
}

type WaitDuration struct {
	Seconds int    `json:"seconds"`
	Kind    string `json:"kind"`
}

func ParseWaitDurationSeconds(text string) *WaitDuration {
	m := wait.FindStringSubmatch(clean(text))
	if m == nil {
		return nil
	}
	n, err := strconv.Atoi(m[2])
	if err != nil || n <= 0 || n > 3600 {
		return nil
	}
	if strings.HasPrefix(strings.ToLower(m[3]), "m") {
		n *= 60
	}
	kind := "wait"
	switch strings.ToLower(m[1]) {
	case "using this nick":
		kind = "nick"
	case "connected", "online":
		kind = "connect"
	}
	return &WaitDuration{n, kind}
}

var (
	credential = regexp.MustCompile(`(?i)^\s*(REGISTER|IDENTIFY|SET\s+PASSWORD|VERIFY|CONFIRM)\s+`)
	email      = regexp.MustCompile(`^\S+\s+(\S+@\S+)$`)
	reply      = regexp.MustCompile(`(?i)(\b(?:with(?:\s+the)?\s+password|your\s+password\s+is|password\s+(?:is|has\s+been\s+(?:set|changed)\s+to|was\s+set\s+to)|pass(?:word)?\s*[:=])\s*(?:[\x02\x1f\x1d\x1e\x16\x0f]|\x03\d{0,2}(?:,\d{1,2})?)*)([^\s\x02\x1f\x1d\x1e\x16\x0f]+)`)
)

func MaskNickServCommand(text string) string {
	m := credential.FindStringSubmatch(text)
	if m == nil {
		return text
	}
	out := m[1] + " ********"
	if strings.EqualFold(m[1], "register") {
		if parts := email.FindStringSubmatch(text[len(m[0]):]); parts != nil {
			out += " " + parts[1]
		}
	}
	return out
}

func MaskNickServReply(text string, secrets []string) string {
	text = reply.ReplaceAllStringFunc(text, func(match string) string {
		m := reply.FindStringSubmatch(match)
		core := strings.TrimRight(m[2], ".,;!?")
		if core == "" {
			return match
		}
		return m[1] + "********" + m[2][len(core):]
	})
	for _, s := range secrets {
		if utf8.RuneCountInString(s) >= 4 {
			text = strings.ReplaceAll(text, s, "********")
		}
	}
	return text
}
