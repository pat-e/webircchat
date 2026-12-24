package irc

import (
	"fmt"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"webircchat/internal/models"
)

func TestSearchReplyHistory(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s, d, f, id := setup(t, true)
		const channel, bot = "#elite-chat", "XDCC-SEARCH"
		s.mu.Lock()
		s.networks[id].Nick = "jack52"
		s.mu.Unlock()
		log := func(from, text string) { t.Helper(); check(t, s.Log(id, channel, "privmsg", from, text)) }
		log("jack52", "!s mortal kombat 1995 remux")
		log(bot, "jack52: Found 5 result(s) (5 online):")
		const broadcast = "NEW MOVIE: [2.2G] - [sam] Chainsaw Man - 12v2 - /msg [EWG]Modek xdcc send #297"
		for i := 1; i <= 5; i++ {
			if i == 3 {
				log(bot, broadcast)
			}
			log(bot, fmt.Sprintf("%d) [ONLINE] #%d 0x [63.7G] [ irc.coreirc.net ] Mortal Kombat 1995 remux %d - /msg windoxDCC xdcc send #%d", i, 22415+i, i, 22415+i))
		}
		time.Sleep(time.Second)
		log(bot, broadcast)
		log("zoe81", "!s another search")
		log(bot, "zoe81: Found 2 result(s)")
		log(bot, "1) another - /msg Bot xdcc send #10")
		rows, err := s.History(id, channel, 1<<50, 100)
		check(t, err)
		if len(rows) != 12 {
			t.Fatal(rows)
		}
		for _, m := range rows {
			if m.Text == broadcast || strings.HasPrefix(m.Text, "1) another") {
				if !m.IsAnnounce || m.IsSearchReply {
					t.Fatal(m)
				}
			}
		}
		visible, err := s.FilteredHistory(id, channel, 1<<50, 100, models.HistoryFilter{HideAnnounces: true})
		check(t, err)
		if len(visible) != 9 || visible[7].FromNick != "zoe81" || visible[7].IsAnnounce || visible[7].IsSearchReply || !visible[1].IsMention {
			t.Fatal(visible)
		}
		for i, m := range visible[2:7] {
			if !m.IsSearchReply || m.IsMention || m.IsAnnounce || len(m.DetectedPacks) != 1 || m.DetectedPacks[0].PackNumber != 22416+i || m.DetectedPacks[0].Bot != "windoxDCC" {
				t.Fatal(m)
			}
		}
		results, err := d.Search("Mortal Kombat")
		check(t, err)
		if len(results) != 5 {
			t.Fatal(results)
		}
		events, _ := f.take()
		if strings.Count(strings.Join(events, "\n"), `"isSearchReply":true`) != 5 {
			t.Fatal(events)
		}
	})
}

func TestSearchReplyWindows(t *testing.T) {
	const result = "1) Movie - /msg Bot xdcc send #42"
	for _, tc := range []struct {
		header string
		want   bool
	}{
		{"", true}, {"me: Found 0 results", false}, {"me: No packs found", false}, {"zoe81: Found 2 results", false},
		{"me: Found 3 results", true},
	} {
		s, _, _, id := setup(t, true)
		check(t, s.Log(id, "#Chat", "privmsg", "me", "!find Movie"))
		if tc.header != "" {
			check(t, s.Log(id, "#chat", "privmsg", "Bot", tc.header))
		}
		check(t, s.Log(id, "#chat", "notice", "bot", result))
		check(t, s.Log(id, "#chat", "privmsg", "Bot", "zoe81: Found 2 results"))
		check(t, s.Log(id, "#chat", "privmsg", "Bot", result))
		rows, err := s.History(id, "#chat", 1<<50, 20)
		check(t, err)
		if rows[len(rows)-3].IsSearchReply != tc.want || rows[len(rows)-1].IsSearchReply {
			t.Fatal(tc.header, rows)
		}
	}
}

func TestSearchReplyLimits(t *testing.T) {
	n := network{searches: map[string]*searchSession{}}
	n.Nick = "me"
	now := time.Now()
	send := func(from, text string, announce bool) bool {
		m := models.Message{Type: "privmsg", FromNick: from, Text: text, IsAnnounce: announce}
		n.trackSearch("#chat", &m, from == "me", now)
		return m.IsSearchReply
	}
	send("me", "!s movie", false)
	now = now.Add(searchAskWindow)
	if send("bot", "1) Movie", true) {
		t.Fatal("expired request")
	}
	send("bot", "me: Found 2 results", false)
	if send("other", "1) Movie", true) || !send("bot", "1) Movie", true) {
		t.Fatal("wrong bot")
	}
	now = now.Add(searchReplyExtend)
	if send("bot", "2) Movie", true) {
		t.Fatal("expired follow-up")
	}
	send("bot", "me: Found 50 results", false)
	for i := range maxSearchReplyLines {
		if !send("bot", "1) Movie", true) {
			t.Fatal(i)
		}
	}
	now = now.Add(time.Second)
	if send("bot", "NEW MOVIE: movie", true) || send("bot", "1) Movie", true) {
		t.Fatal("exceeded limit")
	}
	send("me", "!s movie", false)
	if !send("bot", "me: #42 Movie", true) {
		t.Fatal("single line")
	}
	now = now.Add(searchReplyWindow)
	if send("bot", "1) Movie", true) {
		t.Fatal("expired reply")
	}
}
