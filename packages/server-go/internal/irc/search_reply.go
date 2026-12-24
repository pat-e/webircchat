package irc

import (
	"strings"
	"time"

	"webircchat/internal/models"
	"webircchat/internal/parser"
)

const (
	searchAskWindow     = 15 * time.Second
	searchReplyWindow   = 10 * time.Second
	searchReplyExtend   = 3 * time.Second
	maxSearchReplyLines = 25
)

type searchSession struct {
	askedAt, replyUntil time.Time
	bot                 string
	remaining, shown    int // remaining is -1 for an unknown count
}

// trackSearch runs under Store.mu, before mention and unread classification.
func (n *network) trackSearch(target string, m *models.Message, own bool, now time.Time) {
	key := strings.ToLower(target)
	if own {
		if m.Type == "privmsg" && parser.IsSearchCommand(m.Text) {
			n.searches[key] = &searchSession{askedAt: now}
		}
		return
	}
	if parser.IsBroadcastAnnounce(m.Text) {
		return
	}

	s := n.searches[key]
	if s != nil && ((s.bot == "" && !now.Before(s.askedAt.Add(searchAskWindow))) ||
		(s.bot != "" && !now.Before(s.replyUntil))) {
		delete(n.searches, key)
		s = nil
	}
	prefix := parser.AddressedPrefixNick(m.Text)
	if prefix != "" && !strings.EqualFold(prefix, n.Nick) {
		_, counted := parser.ParseSearchResultCount(m.Text)
		if s != nil && (strings.EqualFold(m.FromNick, s.bot) || (s.bot == "" && counted)) {
			delete(n.searches, key)
		}
		return
	}

	bound := false
	// A counted, addressed header also supports custom channel commands.
	if parser.AddressesNick(m.Text, n.Nick) {
		count, counted := parser.ParseSearchResultCount(m.Text)
		if counted && count == 0 {
			delete(n.searches, key)
			return
		}
		if counted || (s != nil && now.Before(s.askedAt.Add(searchAskWindow))) {
			bound = true
			s = &searchSession{bot: strings.ToLower(m.FromNick), replyUntil: now.Add(searchReplyWindow), remaining: -1}
			if counted {
				s.remaining = min(count, maxSearchReplyLines)
			}
			n.searches[key] = s
		}
	}
	if !m.IsAnnounce || s == nil {
		return
	}
	if s.bot == "" {
		if !parser.IsNumberedSearchResult(m.Text) {
			return
		}
		s.bot, s.replyUntil, s.remaining = strings.ToLower(m.FromNick), now.Add(searchReplyWindow), -1
	} else if !strings.EqualFold(m.FromNick, s.bot) {
		return
	} else if !bound {
		s.replyUntil = now.Add(searchReplyExtend)
	}
	m.IsSearchReply, m.IsAnnounce = true, false
	s.shown++
	if s.remaining > 0 {
		s.remaining--
	}
	if s.remaining == 0 || s.shown >= maxSearchReplyLines {
		delete(n.searches, key)
	}
}
