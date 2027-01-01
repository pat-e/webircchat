package parser

import (
	"reflect"
	"slices"
	"testing"

	"webircchat/internal/models"
)

func TestURLs(t *testing.T) {
	urls := ParseSmartPaste("irc://irc.test:7000/#one,two ircs://host/%23foo irc://[::1]/&dev,%ZZ", "").URLs
	want := []ParsedIrcURL{{"irc.test", 7000, false, []string{"#one", "#two"}}, {"host", 6697, true, []string{"#foo"}}, {"::1", 6667, false, []string{"&dev", "#%ZZ"}}}
	if !reflect.DeepEqual(urls, want) {
		t.Fatal(urls)
	}
}

func TestNIBL(t *testing.T) {
	bot := "ASource|Gerozaemon"
	reqs := ParseSmartPaste("/msg "+bot+" xdcc send #70,#71\nhttps://nibl.co.uk/bots/ASource%7CGerozaemon\nxdcc send 72", "").Requests
	if len(reqs) != 3 {
		t.Fatal(reqs)
	}
	for i, p := range reqs {
		if p.Bot != bot || p.PackNumber != 70+i || p.SSL {
			t.Fatal(p)
		}
	}
}

func TestBatch(t *testing.T) {
	requests := ParseSmartPaste("/msg Bot xdcc batch 10-15\nxdcc batch 10,12,15-17", "").Requests
	var numbers []int
	for _, p := range requests {
		numbers = append(numbers, p.PackNumber)
		if p.Bot != "Bot" {
			t.Fatal(p)
		}
	}
	if !slices.Equal(numbers, []int{10, 11, 12, 13, 14, 15, 10, 12, 15, 16, 17}) {
		t.Fatal(numbers)
	}
	for _, cmd := range []string{"ssend", "sbatch"} {
		reqs := ParseSmartPaste("<Bot>: xdcc "+cmd+" #0,1-1002,2-1002,1004", "").Requests
		if len(reqs) != 1000 || !reqs[0].SSL || reqs[0].Bot != "Bot" || reqs[999].PackNumber != 1001 {
			t.Fatal(cmd, len(reqs))
		}
	}
}

func TestPacks(t *testing.T) {
	for _, c := range []struct{ text, bot, size, name string }{
		{"#123  4x [1.2G] Some.Release.mkv", "Bot", "1.2G", "Some.Release.mkv"},
		{"[#123] [850M] file.zip", "Bot", "850M", "file.zip"},
		{"!bot xdcc send #123", "bot", "", "!bot"},
		{"\x0304[NEW] A Movie (2 GiB) :: /msg Fred xdcc ssend #123", "Fred", "2 GiB", "A Movie"},
	} {
		packs := ParsePackAnnouncements(c.text, "Bot")
		if len(packs) != 1 || packs[0].Bot != c.bot || packs[0].Size != c.size || packs[0].Filename != c.name || packs[0].PackNumber != 123 {
			t.Errorf("%q: %+v", c.text, packs)
		}
	}
}

func TestAnnouncements(t *testing.T) {
	for _, text := range []string{
		"** BEAST **", "** Welcome to the b0nez Yard **", "** (¯`·._.·[ Brought to you by #THE.SOURCE® ]·._.·´¯) **",
		"  \x0304,01** \x02BEAST\x02 **\x0f  ", "\x02** Welcome to the \x0312b0nez Yard **\x0f",
		"For a listing type /msg Bot xdcc list", "To stop this listing type /msg Bot xdcc stop", "To request details type /msg Bot xdcc info",
		"Total transferred: 12 GB", "Current bandwidth: 150 KB/s", "Record bandwidth: 800 KB/s", "/msg Bot xdcc queue",
		"** 6980 packs ** 0 of 1 slot open, Queue: 0/100, Record: 24865.3kB/s",
	} {
		t.Run(text, func(t *testing.T) {
			for _, kind := range []string{"privmsg", "notice", "action"} {
				if IsXdccAnnounce(models.Message{Type: kind, Text: text}) != (kind != "action") {
					t.Fatal(kind)
				}
			}
		})
	}
	for _, text := range []string{"**bold**", "this is **important** text", "hello **world**", "Anyone around?", "I'm looking for a listing of channels", "Search results for current bandwidth: 0 matches"} {
		t.Run(text, func(t *testing.T) {
			if IsXdccAnnounce(models.Message{Type: "privmsg", Text: text}) {
				t.Fatal(text)
			}
		})
	}
	if !IsXdccAnnounce(models.Message{Type: "notice", DetectedPacks: []models.Pack{{}}}) {
		t.Fatal("missed packs")
	}
}

func TestWait(t *testing.T) {
	for text, want := range map[string]*WaitDuration{
		"You must have been using this nick for at least 30 seconds to register.":       {30, "nick"},
		"You must be connected for at least 60 seconds before you can use this command": {60, "connect"},
		"try again in \x02 2 mins": {120, "wait"}, "online for 3 sec": {3, "connect"}, "wait 3601 seconds": nil, "wait 0 minutes": nil, "2 mins": nil,
	} {
		if got := ParseWaitDurationSeconds(text); !reflect.DeepEqual(got, want) {
			t.Errorf("%q: %+v", text, got)
		}
	}
}

func TestMasks(t *testing.T) {
	for in, want := range map[string]string{
		" REGISTER abc test@example.net": "REGISTER ******** test@example.net", "identify foo": "identify ********", "SET PASSWORD foo": "SET PASSWORD ********", "VERIFY x": "VERIFY ********", "CONFIRM foo": "CONFIRM ********", "HELP REGISTER": "HELP REGISTER",
	} {
		if got := MaskNickServCommand(in); got != want {
			t.Errorf("%s: %s", in, got)
		}
	}
	for in, want := range map[string]string{
		"Your password is \x02abc\x02.": "Your password is \x02********\x02.", "pass: foo!?": "pass: ********!?", "password has been set to abc.": "password has been set to ********.", "ok custom and xy": "ok ******** and xy",
	} {
		if got := MaskNickServReply(in, []string{"custom", "xy"}); got != want {
			t.Errorf("%s: %s", in, got)
		}
	}
}

func TestParseNukedRelease(t *testing.T) {
	const rel = "Thieves.Highway.2025.2160p.HDR.WEB.H265-MEE"
	for text, want := range map[string]string{
		"\x0304" + rel + "\x0f has been \x02NUKED!\x02 [mislabeled.HDR.2160p_rule.19.4]": rel,
		"[NUKE] Some.Release.2026-GRP reason":                                            "Some.Release.2026-GRP",
		rel + " has been NUKED! [mislabeled.HDR.2160p_rule.19.4]":                        rel,
		"[NUKE] Some.Release.2026-GRP":                                                   "Some.Release.2026-GRP",
		"nuked: Some_Release":                                                            "Some_Release",
		"short.txt has been NUKED!":                                                      "",
		"[NUKE] conversation":                                                            "",
		"I heard " + rel + " has been NUKED!":                                            "",
		"Anyone around?":                                                                 "",
	} {
		if got := ParseNukedRelease(text); got != want {
			t.Errorf("%q: got %q, want %q", text, got, want)
		}
		if IsXdccAnnounce(models.Message{Target: "#ELITEWAREZ", Type: "privmsg", Text: text}) != (want != "") {
			t.Errorf("unexpected announce classification: %q", text)
		}
	}
}

func TestUnnukedAnnounces(t *testing.T) {
	for _, tc := range []struct {
		text string
		want bool
	}{
		{"Thieves.Highway.2025.2160p.HDR.WEB.H265-MEE has been UN-NUKED! [get.dirfix]", true},
		{"Some.Release.2026-GRP has been UNNUKED!", true},
		{"[UNNUKE] Some.Release.2026-GRP", true},
		{"[UN-NUKE] Some.Release.2026-GRP", true},
		{"\x0304Some.Release.2026-GRP\x0f has been \x02UN-NUKED!\x02", true},
		{"short.txt has been UN-NUKED!", false},
		{"[UNNUKE] conversation", false},
		{"I heard Some.Release.2026-GRP has been UN-NUKED!", false},
	} {
		if got := ParseNukedRelease(tc.text); got != "" {
			t.Errorf("%q: unexpected nuked release %q", tc.text, got)
		}
		if IsXdccAnnounce(models.Message{Target: "#ELITEWAREZ", Type: "privmsg", Text: tc.text}) != tc.want {
			t.Errorf("unexpected announce classification: %q", tc.text)
		}
	}
}

func TestSubscriptionAnnounces(t *testing.T) {
	for _, tc := range []struct {
		text string
		want bool
	}{
		{"SUBS: Found 1 Online User With Subscription for Ranma.1-2.2024.S03E12.1080p.NF.WEB-DL.DDP5.1.H264-GeneMige", true},
		{"SUBS: Found 2 Online Users With Subscriptions for Emily.in.Paris.S06E09.1080p.WEB.h264-ETHEL", true},
		{"\x0304SUBS:\x0f Found \x03031\x0f Online User With Subscription for Foo.Bar-GRP", true},
		{"!search Strike S06", false},
		{"!sub TV-X265 The.Spot.S01*1080p*MeGusta", false},
		{"!movies", false},
		{"anyone have subs for this?", false},
	} {
		for _, kind := range []string{"privmsg", "notice"} {
			if got := IsXdccAnnounce(models.Message{Type: kind, Text: tc.text}); got != tc.want {
				t.Errorf("%s %q: got %t, want %t", kind, tc.text, got, tc.want)
			}
		}
	}
}

func TestSearchParsing(t *testing.T) {
	for text, want := range map[string]int{
		"jack52: Found 5 result(s) (5 online):": 5, "Found 12 results": 12, "Found 0 results": 0,
		"Showing 3 matches": 3, "Displaying 4 files": 4, "Top 1 hit": 1, "No packs found": 0,
		"no matches found": 0, "Found 5 people": -1,
	} {
		if got, ok := ParseSearchResultCount(text); ok != (want >= 0) || ok && got != want {
			t.Errorf("%q: %d %v", text, got, ok)
		}
	}
	for _, text := range []string{"NEW MOVIE: film", "NEW TV: show", "[NEW] release", "New Pack: file",
		"NUKED: Some.Release.2026", "Some.Release.2026 has been UN-NUKED",
		"SUBS: Found 3 Online Users With Subscriptions for anime", "2 slots open", "** bot status **", "For a listing type !list"} {
		if !IsBroadcastAnnounce(text) {
			t.Error(text)
		}
	}
	if !IsSearchCommand("\x02@FiNd film") || IsSearchCommand("!stuff") || !IsNumberedSearchResult("12. foo") || IsNumberedSearchResult("123) foo") || IsBroadcastAnnounce("1) movie - /msg Bot xdcc send #42") {
		t.Fatal("bad search classification")
	}
	if !AddressesNick("hi [Jack]-52, here", "[jack]-52") || AddressesNick("xjack52 jack52-away", "jack52") {
		t.Fatal("nick boundaries")
	}
	for text, want := range map[string]string{"\x02Jack52: hi": "Jack52", "[nick], hi": "[nick]", "NEW: hi": "", "SUBS: hi": "", "1: hi": "", "nick:hi": ""} {
		if got := AddressedPrefixNick(text); got != want {
			t.Errorf("%q: %q", text, got)
		}
	}
}

func TestRemovedPacks(t *testing.T) {
	for text, want := range map[string]int{
		"removed - #22301 - Superman Batman Apocalypse (2010) - 720p BdRip.mp4 (file deleted)":                            22301,
		"\x0304removed\x0f - \x02#22301\x02 - \x0312,01Superman Batman Apocalypse (2010) - 720p BdRip.mp4 (file deleted)": 22301,
		"removed - #7 - xdcc send #9.mkv":                       7,
		"Removed Pack 42 [Some.File.mkv]":                       42,
		"\x02Removed Pack 42\x02 [Some File.mkv]":               42,
		"Removed Pack #42":                                      42,
		"Removed Pack #42 Some.File.mkv":                        42,
		"Removed Pack #42 - Some File.mkv":                      42,
		"Removed Pack #42 [a.mkv] (file deleted)":               42,
		"[Pack 42] removed":                                     42,
		"iroffer: [Pack 42] removed":                            42,
		"\x0303iroffer\x03: [\x02Pack 42\x02] removed":          42,
		"removed - 176 packs (files deleted)":                   0,
		"removed - 1 pack (file deleted)":                       0,
		"\x0304removed\x0f - \x02176\x02 packs (files deleted)": 0,
	} {
		if got := ParseRemovedPack(text); got != want {
			t.Errorf("%q: got %d, want %d", text, got, want)
		}
		if packs := ParsePackAnnouncements(text, "Bot"); len(packs) != 0 {
			t.Errorf("%q: %+v", text, packs)
		}
		for _, kind := range []string{"privmsg", "notice", "action"} {
			if got := IsXdccAnnounce(models.Message{Type: kind, Text: text}); got != (kind != "action") {
				t.Errorf("%s %q: %t", kind, text, got)
			}
		}
		if !IsBroadcastAnnounce(text) {
			t.Errorf("%q can be a search reply", text)
		}
	}
	for _, text := range []string{
		"I removed #1 from my list", "removed #1 from my list", "removed - #0 - file.mkv", "Removed Pack 0",
		"removed pack 42 from my list", "Removed pack #42 because it was broken", "removed pack 42 yesterday, sorry",
		"someone removed pack 42", "bot removed - #5 - file.mkv", "removed - 5 people", "removed - 176 packs of cards from my desk",
		"I got [Pack 42] removed", "[Pack 42] removed by mistake?", "who said: [Pack 42] removed", "is [Pack 42] removed?",
		"removed packs", "removed - #99999999999999999999 - file.mkv",
	} {
		if got := ParseRemovedPack(text); got != 0 {
			t.Errorf("%q: got %d", text, got)
		}
		if IsXdccAnnounce(models.Message{Type: "privmsg", Text: text}) {
			t.Errorf("%q is chat", text)
		}
	}
}

func TestTransferCompleted(t *testing.T) {
	for text, want := range map[string]bool{
		"** Transfer Completed (1 GB, 3m, 5 MB/s)": true, "** \x02Trans\x02fer \x0303succeeded": true, "transfer  finished.": true,
		"** Sending you pack #1": false, "** Transfer failed": false, "Transfer incomplete": false, "Transfers completed today: 5": false,
	} {
		if got := IsTransferCompleted(text); got != want {
			t.Errorf("%q: %t", text, got)
		}
	}
}

func TestMissingPack(t *testing.T) {
	for text, want := range map[string]int{
		"** Invalid Pack Number, Try Again": 0, "Invalid Pack Number": 0, "\x02Invalid Pack\x02 Number": 0, "invalid pack": 0,
		"Invalid pack, removed from queue": 0, "Invalid pack number: #5": 5, "No such pack": 0, "No such pack #5!": 5,
		"Pack #5 does not exist": 5, "Pack 5 doesn't exist.": 5, "Pack #5 not found": 5, "Pack not found": 0,
		"No such pack (use pack 1-500)": 0,
	} {
		if n, missing := ParseMissingPack(text); !missing || n != want {
			t.Errorf("%q: %d %t", text, n, missing)
		}
	}
	for _, text := range []string{
		"** All Slots Full, Added you to the main queue for pack 5 in position 3", "Queue full, pack #5 not found in queue",
		"Pack #5 does not exist in your queue", "Pack #5 is busy, try later", "Invalid pack password", "You are banned", "DCC timeout",
		"You already requested that pack", "Too many requests, invalid pack", "Pack #5: file not found on disk, try again later",
		"Request throttled", "Unknown command",
	} {
		if n, missing := ParseMissingPack(text); missing || n != 0 {
			t.Errorf("%q: %d %t", text, n, missing)
		}
	}
}
