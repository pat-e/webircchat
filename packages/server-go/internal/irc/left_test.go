package irc

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"webircchat/internal/models"
)

// packs lists the channel and filename of every indexed pack.
func (m *server) packs() string {
	m.Helper()
	found, err := m.db.Search("")
	check(m.T, err)
	out := []string{}
	for _, p := range found {
		out = append(out, p.Channel+" "+p.Filename)
	}
	slices.Sort(out)
	return strings.Join(out, ",")
}

func (m *server) index(channel, bot string, first int, names ...string) {
	m.Helper()
	for i, name := range names {
		_, err := m.db.Message(models.Message{NetworkID: m.id, Target: channel, DetectedPacks: []models.Pack{{Bot: bot, PackNumber: first + i, Filename: name}}})
		check(m.T, err)
	}
}

func (m *server) enter(channel, users string) []string {
	return []string{":me!u@h JOIN " + channel, ":irc.test 353 me = " + channel + " :me " + users, ":irc.test 366 me " + channel + " :end"}
}

func (m *server) login(leave time.Duration) {
	m.Helper()
	m.transport.(*engine).leave = leave
	m.connect()
	m.expect("NICK me", userLine)
}

func TestLeftChannelLosesPacks(t *testing.T) {
	m := mock(t, nil, Hooks{})
	m.login(300 * time.Millisecond)
	m.sync(slices.Concat([]string{welcome}, m.enter("#bad", "Bad Shared"), m.enter("#good", "Shared Good"), m.enter("#kick", "Kicker"))...)
	m.index("#bad", "Bad", 1, "bad1", "bad2")
	m.index("#BAD", "Bad", 3, "bad3") // Another spelling of the same channel.
	m.index("#bad", "Shared", 1, "shared")
	m.index("#good", "Good", 1, "good")
	m.index("#kick", "Kicker", 1, "kick")
	check(t, m.Send(m.id, "#bad", "/part #bad"))
	m.expect("PART #bad")
	m.sync(":me!u@h PART #bad", ":op!u@h KICK #kick me :bye")
	m.wait(func() bool { return m.packs() == "#good good,#good shared,#kick kick" })
	// Until the next snapshot, a crash could bring the packs back.
	left, err := m.db.LeftChannels(m.id)
	check(t, err)
	if len(left) != 1 {
		t.Fatal(left)
	}
	m.wait(func() bool {
		check(t, m.db.SavePacks())
		left, err := m.db.LeftChannels(m.id)
		check(t, err)
		return len(left) == 0
	})
	time.Sleep(1200 * time.Millisecond) // A tick later the kick still changes nothing.
	if got := m.packs(); got != "#good good,#good shared,#kick kick" {
		t.Fatal(got)
	}
}

func TestRejoinKeepsPacks(t *testing.T) {
	m := mock(t, nil, Hooks{})
	m.login(1500 * time.Millisecond)
	m.sync(append([]string{welcome}, m.enter("#a", "Bot")...)...)
	m.index("#a", "Bot", 1, "file")
	m.sync(":me!u@h PART #a")
	if left, err := m.db.LeftChannels(m.id); err != nil || len(left) != 1 {
		t.Fatal(left, err)
	}
	m.sync(m.enter("#a", "Bot")...)
	time.Sleep(2800 * time.Millisecond)
	if left, err := m.db.LeftChannels(m.id); err != nil || len(left) != 0 || m.packs() != "#a file" {
		t.Fatal(left, err, m.packs())
	}
}

func TestLeftChannelSurvivesReconnect(t *testing.T) {
	m := mock(t, nil, Hooks{})
	m.login(time.Hour)
	m.sync(slices.Concat([]string{welcome}, m.enter("#gone", "Bot"), m.enter("#stay", "Other"))...)
	m.index("#gone", "Bot", 1, "gone")
	m.index("#stay", "Other", 1, "stay")
	m.sync(":me!u@h PART #gone")
	// Forget the state in memory, as a restart does. A lost connection must
	// not remove the packs of #stay.
	check(t, m.Store.Disconnect(m.id))
	m.Store.mu.Lock()
	delete(m.networks, m.id)
	m.Store.mu.Unlock()
	m.login(0)
	m.send(welcome)
	m.expect("JOIN #stay")
	m.sync(":me!u@h JOIN #stay")
	time.Sleep(1200 * time.Millisecond)
	if got := m.packs(); got != "#gone gone,#stay stay" {
		t.Fatal("removed before the user lists arrived: " + got)
	}
	m.sync(":irc.test 353 me = #stay :me Other", ":irc.test 366 me #stay :end")
	m.wait(func() bool { return m.packs() == "#stay stay" })
}

func TestLeftChannelIsRemovedInSteps(t *testing.T) {
	m := mock(t, nil, Hooks{})
	names := make([]string, dropStep+1)
	var batch []models.Message
	for i := range names {
		batch = append(batch, models.Message{NetworkID: m.id, Target: "#a", DetectedPacks: []models.Pack{{Bot: fmt.Sprint("Bot", i%2), PackNumber: i, Filename: "file"}}})
	}
	_, err := m.db.SaveMessagesBatch(batch)
	check(t, err)
	m.login(0)
	m.sync(append([]string{welcome}, m.enter("#a", "Bot0 Bot1")...)...)
	m.sync(":me!u@h PART #a")
	count := func() int { n, err := m.db.PackCount(); check(t, err); return n }
	m.wait(func() bool { return count() == 1 })
	m.wait(func() bool { return count() == 0 })
}

// Databases from before v1.2.14 do not say which channels were left.
func TestFindLeftOnce(t *testing.T) {
	m := mock(t, map[string]any{"autoJoin": []string{"#Auto"}}, Hooks{})
	other, err := m.db.SaveNetwork("", patch(t, `{"host":"other.test"}`))
	check(t, err)
	for _, ch := range []string{"#auto", "#Joined", "#old", "Bot"} {
		m.index(ch, "Bot"+ch, 1, "file")
	}
	_, err = m.db.Message(models.Message{NetworkID: other.ID, Target: "#unknown", DetectedPacks: []models.Pack{{Bot: "b", PackNumber: 1, Filename: "f"}}})
	check(t, err)
	m.session.Update(m.id, false, "#joined", true)
	left := func(id string) string {
		channels, err := m.db.LeftChannels(id)
		check(t, err)
		return fmt.Sprint(len(channels), channels["#old"].IsZero())
	}
	m.db.UntrackedLeft = false
	check(t, m.findLeft())
	if got := left(m.id); got != "0 true" {
		t.Fatal(got)
	}
	m.db.UntrackedLeft = true
	check(t, m.findLeft())
	if left(m.id) != "1 false" || left(other.ID) != "0 true" {
		t.Fatal(left(m.id), left(other.ID))
	}
}
