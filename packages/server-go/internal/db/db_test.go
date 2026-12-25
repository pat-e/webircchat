package db

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"webircchat/internal/config"
	"webircchat/internal/models"
)

func check(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func patch(t testing.TB, s string) config.Patch {
	t.Helper()
	var p config.Patch
	check(t, json.Unmarshal([]byte(s), &p))
	return p
}

func conf(t testing.TB) config.Config {
	c, err := config.Load()
	check(t, err)
	c.ConfigDir = t.TempDir()
	return c
}

func open(t testing.TB, c config.Config) *DB {
	t.Helper()
	d, err := Open(c)
	check(t, err)
	t.Cleanup(func() { d.Close() })
	return d
}

func network(t testing.TB, d *DB) models.Network {
	n, err := d.SaveNetwork("", patch(t, `{"host":"irc.test","tls":true,"performCommands":["/msg NickServ IDENTIFY mypass"]}`))
	check(t, err)
	return n
}

func TestSchema(t *testing.T) {
	d := open(t, conf(t))
	for name, want := range map[string]string{"journal_mode": "wal", "synchronous": "1", "busy_timeout": "5000", "wal_autocheckpoint": "8000", "temp_store": "2", "foreign_keys": "1", "auto_vacuum": "2", "journal_size_limit": "33554432"} {
		var got string
		check(t, d.sql.QueryRow("PRAGMA "+name).Scan(&got))
		if got != want {
			t.Errorf("%s=%s", name, got)
		}
	}
	for _, table := range []string{"networks", "settings", "messages", "channel_packs", "xdcc_transfers", "alerts"} {
		var count int
		check(t, d.sql.QueryRow("SELECT count(*) FROM "+table).Scan(&count))
	}
}

func TestLegacyMigrationAndNodeNumericTypes(t *testing.T) {
	c := conf(t)
	old, err := sql.Open("sqlite", filepath.Join(c.ConfigDir, "webircchat.db"))
	check(t, err)
	legacy := strings.NewReplacer(",saslEnabled INTEGER DEFAULT 0,saslUseNickServ INTEGER DEFAULT 0", "", ",autoResume INTEGER DEFAULT 0", "", ",isAnnounce INTEGER NOT NULL DEFAULT 0", "", ",isSearchReply INTEGER NOT NULL DEFAULT 0", "").Replace(schema)
	_, err = old.Exec(legacy + `
 INSERT INTO networks VALUES('n','name','host',6697,1.0,0.0,'nick','','user','real','pw','account','secret','[]','[]',1.0,1700000000000.0);
 INSERT INTO messages VALUES(1,'n','#a','notice','nick','test',1700000000001.0,1.0,'[]');
 INSERT INTO channel_packs VALUES(1,'n','#a','bot',2.0,'demo','2G',2147483648.0,1700000000000.0);
 INSERT INTO xdcc_transfers VALUES('t','n','#a','bot',2.0,'demo',2147483648.0,1073741824.0,'paused',NULL,NULL,'',NULL,NULL,NULL,0.0,NULL,1.0,1700000000000.0,1700000000001.0,NULL);`)
	check(t, err)
	check(t, old.Close())
	d := open(t, c)
	n, err := d.Network("n")
	check(t, err)
	if !n.SASLEnabled || n.SASLUseNickServ || !n.TLS || !n.AutoConnect || n.CreatedAt != 1700000000000 {
		t.Fatal(n)
	}
	msgs, err := d.History("n", "#A", 10, 5)
	check(t, err)
	if len(msgs) != 1 || !msgs[0].IsMention || msgs[0].Timestamp != 1700000000001 {
		t.Fatal(msgs)
	}
	results, err := d.Search("demo")
	check(t, err)
	if len(results) != 1 || *results[0].SizeBytes != 2147483648 {
		t.Fatal(results)
	}
	transfers, err := d.Transfers()
	check(t, err)
	if len(transfers) != 1 || transfers[0].AutoResume || *transfers[0].TotalBytes != 2147483648 {
		t.Fatal(transfers)
	}
	n, err = d.SaveNetwork("n", patch(t, `{"name":"new","id":"other"}`))
	check(t, err)
	if n.ID != "n" || n.Password != "pw" || n.SASLPassword != "secret" {
		t.Fatal(n)
	}
}

func TestSettingsAndNetworks(t *testing.T) {
	c := conf(t)
	d := open(t, c)
	s, err := d.UpdateSettings(patch(t, `{"defaultNick":"new","debugShowPasswords":true,"debugLogEnabled":true,"defaultNickServPassword":"secret"}`))
	check(t, err)
	if !s.Public().HasDefaultNickServPassword {
		t.Fatal(s)
	}
	n := network(t, d)
	if n.Name != n.Host || n.Port != 6697 || n.Nick != "new" || !strings.HasPrefix(n.Username, "wirc") {
		t.Fatal(n)
	}
	_, err = d.UpdateSettings(patch(t, `{"hasDefaultNickServPassword":false,"maxPerBot":5}`))
	check(t, err)
	check(t, d.Close())
	d = open(t, c)
	s = d.Settings()
	if !s.ChatlogAutoExportOnClear || !s.ChatlogExcludeAnnounces || s.ChatRetentionDays != 0 {
		t.Fatal(s)
	}
	if s.MaxPerBot != 5 || s.DefaultUsername != n.Username || s.DefaultNickServPassword != "secret" || s.DebugShowPasswords || !s.DebugLogEnabled {
		t.Fatal(s)
	}
	for _, body := range []string{`{"defaultNick":"bad nick"}`, `{"maxPerBot":0}`, `{"autoExtract":null}`, `{"bogus":true}`, `{"publicIp":"::1"}`, `{"chatRetentionDays":-1}`, `{"chatRetentionDays":3651}`, `{"chatRetentionDays":1.5}`, `{"chatlogExcludeAnnounces":null}`} {
		if _, err = d.UpdateSettings(patch(t, body)); err == nil {
			t.Error(body)
		}
	}
}

func TestHistoryAndMasking(t *testing.T) {
	c := conf(t)
	c.History = 2
	d := open(t, c)
	n := network(t, d)
	_, err := d.UpdateSettings(patch(t, `{"defaultNickServPassword":"private"}`))
	check(t, err)
	for _, m := range []models.Message{
		{Text: "gone"}, {FromNick: "me", Text: "REGISTER abc mail@example.org"}, {FromNick: "NickServ", Text: "mypass and private"},
	} {
		m.NetworkID = n.ID
		m.Target = "NickServ"
		_, err = d.Message(m)
		check(t, err)
	}
	history, err := d.History(n.ID, "nickserv", 99, 10)
	check(t, err)
	if len(history) != 2 || history[0].Text != "REGISTER ******** mail@example.org" || history[1].Text != "******** and ********" {
		t.Fatal(history)
	}
	page, err := d.History(n.ID, "NickServ", history[1].ID, 1)
	check(t, err)
	if len(page) != 1 || page[0].ID != history[0].ID {
		t.Fatal(page)
	}
	var raw string
	check(t, d.sql.QueryRow("SELECT text FROM messages WHERE id=?", history[1].ID).Scan(&raw))
	if raw != "mypass and private" {
		t.Fatal(raw)
	}
}

func TestBatchedPruning(t *testing.T) {
	c := conf(t)
	c.History = 100
	d := open(t, c)
	m := models.Message{NetworkID: network(t, d).ID, Target: "#test"}
	add := func(count, want int) {
		t.Helper()
		for range count {
			_, err := d.Message(m)
			check(t, err)
		}
		rows, err := d.History(m.NetworkID, "#TEST", 1000, 500)
		check(t, err)
		if len(rows) != want {
			t.Fatalf("got %d want %d", len(rows), want)
		}
	}
	add(150, 149) // pruned to the limit once for every 50 new rows
	add(1, 100)
	add(3, 103)
	check(t, d.Close())
	d = open(t, c)
	add(1, 100)
}

func TestLiteralPackSearchAndCascade(t *testing.T) {
	d := open(t, conf(t))
	m := models.Message{NetworkID: network(t, d).ID, Target: "#Test", DetectedPacks: []models.Pack{
		{Bot: "Bot", PackNumber: 1, Filename: `A_100%\demo`, Size: "1.5 GiB"}, {Bot: "Bot", PackNumber: 2, Filename: "Ax100zdemo"}, {Bot: "Bot", PackNumber: 3},
	}}
	_, err := d.Message(m)
	check(t, err)
	for q, want := range map[string]int{"BOT TEST  demo demo": 2, `\`: 1, "%": 1, "_": 1, "demo absent": 0, "": 2} {
		got, err := d.Search(q)
		check(t, err)
		if len(got) != want {
			t.Error(q, got)
		}
	}
	_, size, err := d.PackInfo(m.NetworkID, "BOT", 1)
	check(t, err)
	if *size != 1610612736 {
		t.Fatal(size)
	}
	m.DetectedPacks = []models.Pack{{Bot: "bot", PackNumber: 1, Filename: "replacement"}}
	_, err = d.Message(m)
	check(t, err)
	bots, err := d.ChannelBots(m.NetworkID, "#test")
	check(t, err)
	if len(bots) != 1 {
		t.Fatal(bots)
	}
	count, err := d.PackCount()
	check(t, err)
	if count != 2 {
		t.Fatal(count)
	}
	check(t, d.DeleteNetwork(m.NetworkID))
	count, err = d.PackCount()
	check(t, err)
	if count != 0 {
		t.Fatal(count)
	}
}

func TestTransfersAlertsAndReset(t *testing.T) {
	d := open(t, conf(t))
	n := network(t, d)
	v := models.Transfer{ID: "first", NetworkID: n.ID, AutoResume: true, Status: "paused"}
	check(t, d.SaveTransfer(v))
	v.Status = "queued"
	check(t, d.SaveTransfer(v))
	ts, err := d.Transfers()
	check(t, err)
	if len(ts) != 1 || ts[0] != v {
		t.Fatal(ts)
	}
	a := models.Alert{ID: "a", Status: "active", Count: 1}
	check(t, d.SaveAlert(a))
	a.Count++
	check(t, d.SaveAlert(a))
	alerts, err := d.ActiveAlerts()
	check(t, err)
	if len(alerts) != 1 || alerts[0] != a {
		t.Fatal(alerts)
	}
	check(t, d.DeleteAlerts([]string{"a"}))
	check(t, d.SaveAlert(a))
	check(t, d.Reset())
	for _, table := range []string{"networks", "alerts", "xdcc_transfers", "settings"} {
		var count int
		check(t, d.sql.QueryRow("SELECT count(*) FROM "+table).Scan(&count))
		if table == "settings" {
			count--
		}
		if count != 0 {
			t.Fatal(table)
		}
	}
}

func TestChatlogSettingsOnOldDatabase(t *testing.T) {
	c := conf(t)
	d := open(t, c)
	_, err := d.UpdateSettings(patch(t, `{"chatlogAutoExportOnClear":false,"chatlogExcludeAnnounces":false,"chatRetentionDays":30}`))
	check(t, err)
	check(t, d.Close())
	d = open(t, c)
	if s := d.Settings(); s.ChatlogAutoExportOnClear || s.ChatlogExcludeAnnounces || s.ChatRetentionDays != 30 {
		t.Fatal(s)
	}
	_, err = d.sql.Exec("DELETE FROM settings WHERE key LIKE 'chat%'")
	check(t, err)
	check(t, d.Close())
	d = open(t, c)
	if s := d.Settings(); !s.ChatlogAutoExportOnClear || !s.ChatlogExcludeAnnounces || s.ChatRetentionDays != 0 {
		t.Fatal(s)
	}
}

func TestMessagesBefore(t *testing.T) {
	d := open(t, conf(t))
	n := network(t, d)
	for _, m := range []models.Message{
		{Target: "#a", FromNick: "bob", Text: "second", Timestamp: 20},
		{Target: "#A", FromNick: "bob", Text: "first", Timestamp: 10},
		{Target: "#a", FromNick: "bob", Text: "new", Timestamp: 30},
		{Target: "NickServ", FromNick: "me", Text: "IDENTIFY raw", Timestamp: 5},
		{Target: "#new", FromNick: "bob", Text: "new", Timestamp: 30},
	} {
		m.NetworkID, m.Type = n.ID, "privmsg"
		_, err := d.Message(m)
		check(t, err)
	}
	texts := func(target string, cutoff int64) string {
		t.Helper()
		messages, err := d.MessagesBefore(n.ID, target, cutoff)
		check(t, err)
		var texts []string
		for _, m := range messages {
			texts = append(texts, m.Text)
		}
		return strings.Join(texts, ",")
	}
	if got := texts("#a", 30) + "|" + texts("nickserv", 30); got != "first,second|IDENTIFY ********" {
		t.Fatal(got)
	}
	buffers, err := d.BuffersBefore(30)
	check(t, err)
	if len(buffers) != 2 || !strings.EqualFold(buffers[0].Target, "#a") || buffers[1] != (Buffer{n.ID, "NickServ"}) {
		t.Fatal(buffers)
	}
	check(t, d.DeleteMessagesBefore(n.ID, "#A", 30))
	if got := texts("#a", 100) + "|" + texts("NickServ", 100); got != "new|IDENTIFY ********" {
		t.Fatal(got)
	}
}

func TestAnnouncesHaveTheirOwnLimit(t *testing.T) {
	t.Parallel()
	c := conf(t)
	c.History = 2000
	d := open(t, c)
	id := network(t, d).ID
	add := func(count int, announce bool, text string) {
		t.Helper()
		batch := make([]models.Message, count)
		for i := range batch {
			batch[i] = models.Message{NetworkID: id, Target: "#Chat", Type: "privmsg", Text: fmt.Sprintf("%s%d", text, i), IsAnnounce: announce}
		}
		_, err := d.SaveMessagesBatch(batch)
		check(t, err)
	}
	kept := func(announce bool) []models.Message {
		t.Helper()
		all, err := d.History(id, "#chat", 1<<50, 1<<20)
		check(t, err)
		return slices.DeleteFunc(all, func(m models.Message) bool { return m.IsAnnounce != announce })
	}
	add(2000, false, "human")
	for range 10 {
		add(50, true, "bot")
	}
	if human, bots := kept(false), kept(true); len(human) != 2000 || human[0].Text != "human0" || len(bots) != 200 {
		t.Fatal(len(human), len(bots))
	}
	// Conversation has its own limit, reported in order and in bounded chunks.
	var pruned []models.Message
	fail := errors.New("disk full")
	d.OnPrune = func(p Pruned) error {
		if p.Noise != (len(p.Messages) == 0) || len(p.Messages) > pruneChunk {
			t.Error(p.Noise, len(p.Messages))
		}
		if p.Noise {
			return nil
		}
		d.Settings() // must not deadlock
		if p.Target != "#chat" || p.LastID != p.Messages[len(p.Messages)-1].ID {
			t.Error(p.Target, p.LastID)
		}
		if fail != nil {
			return fail
		}
		pruned = append(pruned, p.Messages...)
		return nil
	}
	add(1100, false, "new")
	if len(kept(false)) != 3100 {
		t.Fatal("deleted messages that were not archived")
	}
	fail = nil
	add(100, false, "newer")
	if human := kept(false); len(human) != 2000 || len(pruned) != 1200 || human[0].ID <= pruned[1199].ID || len(kept(true)) != 200 {
		t.Fatal(len(human), len(pruned))
	}
	for i, m := range pruned {
		if m.Text != fmt.Sprintf("human%d", i) {
			t.Fatal(i, m.Text)
		}
	}
}

func TestSmallHistoryAlsoCapsAnnounces(t *testing.T) {
	c := conf(t)
	c.History = 3
	d := open(t, c)
	id := network(t, d).ID
	for i := range 10 {
		_, err := d.Message(models.Message{NetworkID: id, Target: "#a", IsAnnounce: i%2 == 0})
		check(t, err)
	}
	all, err := d.History(id, "#a", 1<<50, 100)
	check(t, err)
	announces := 0
	for _, m := range all {
		if m.IsAnnounce {
			announces++
		}
	}
	if len(all) != 6 || announces != 3 {
		t.Fatal(len(all), announces)
	}
}

func TestAnnounceMigration(t *testing.T) {
	c := conf(t)
	d := open(t, c)
	id := network(t, d).ID
	pack := []models.Pack{{Bot: "Bot", PackNumber: 5}}
	for _, m := range []models.Message{
		{Target: "#a", Type: "privmsg", Text: "hello"},
		{Target: "#a", Type: "privmsg", Text: "pack", DetectedPacks: pack},
		{Target: "&a", Type: "notice", Text: "250 packs offered"},
		{Target: "Bot", Type: "privmsg", Text: "pack", DetectedPacks: pack},
	} {
		m.NetworkID = id
		_, err := d.Message(m)
		check(t, err)
	}
	_, err := d.sql.Exec("DROP INDEX messages_prune; ALTER TABLE messages DROP COLUMN isAnnounce")
	check(t, err)
	check(t, d.Close())
	for range 2 {
		d = open(t, c)
		got := ""
		for _, target := range []string{"#a", "&a", "Bot"} {
			rows, err := d.History(id, target, 1<<50, 10)
			check(t, err)
			for _, m := range rows {
				got += fmt.Sprint(m.IsAnnounce, " ")
			}
		}
		if got != "false true true false " {
			t.Fatal(got)
		}
		var name string
		check(t, d.sql.QueryRow("SELECT name FROM sqlite_master WHERE type='index' AND name='messages_prune'").Scan(&name))
		check(t, d.Close())
	}
}

func TestSearchReplyMigration(t *testing.T) {
	c := conf(t)
	d := open(t, c)
	id := network(t, d).ID
	m := models.Message{NetworkID: id, Target: "#chat", Type: "privmsg", Text: "old"}
	_, err := d.Message(m)
	check(t, err)
	_, err = d.sql.Exec("ALTER TABLE messages DROP COLUMN isSearchReply")
	check(t, err)
	check(t, d.Close())
	d = open(t, c)
	m.IsSearchReply = true
	_, err = d.Message(m)
	check(t, err)
	check(t, d.Close())
	d = open(t, c)
	defer d.Close()
	rows, err := d.History(id, "#chat", 1<<50, 10)
	check(t, err)
	if len(rows) != 2 || rows[0].IsSearchReply || !rows[1].IsSearchReply {
		t.Fatal(rows)
	}
}
