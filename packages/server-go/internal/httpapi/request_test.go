package httpapi

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"webircchat/internal/irc"
	"webircchat/internal/models"
)

const channelRequestPath = "/api/xdcc/channel-request"

type channelRequestResult struct {
	OK                          bool
	NetworkID, Channel, Command string
}

func TestChannelRequestJoined(t *testing.T) {
	f := setup(t, "", "", "")
	id := f.network(true)
	must(t, f.irc.SetJoined(id, "#The.Lounge", true))
	want := channelRequestResult{true, id, "#The.Lounge", "!get A File.mkv"}
	for _, network := range []string{`"networkId":"` + id + `"`, `"host":"IRC.Test"`, `"networkId":"old","host":"irc.test"`} {
		got := call[channelRequestResult](f, "POST", channelRequestPath, `{`+network+`,"requestChannel":"#THE.LOUNGE","command":" !get A File.mkv ","bot":"Bot","packNumber":3,"filename":"A File.mkv"}`)
		if got != want {
			t.Fatal(got)
		}
		if lines := f.wire.take(); !slices.Equal(lines, []string{"PRIVMSG #The.Lounge :!get A File.mkv"}) {
			t.Fatal(lines)
		}
	}
	history := call[[]models.Message](f, "GET", "/api/networks/"+id+"/messages?target=%23The.Lounge", "")
	if len(history) != 3 || history[0].Text != "!get A File.mkv" || history[0].FromNick != "me" {
		t.Fatal(history)
	}
	// Custom commands are text for the channel, never slash commands.
	f.request("POST", channelRequestPath, `{"networkId":"`+id+`","requestChannel":"#the.lounge","command":"/quit"}`, "", 200)
	if lines := f.wire.take(); !slices.Equal(lines, []string{"PRIVMSG #The.Lounge :/quit"}) {
		t.Fatal(lines)
	}
	// The default policy accepts the requested file without a prompt.
	f.queue.HandleDCC(id, "Other", "DCC SEND A_File.mkv 2130706433 1 3")
	if items := f.queue.Transfers(); len(items) != 1 || items[0].Filename != "A_File.mkv" || len(f.queue.Offers()) != 0 {
		t.Fatal(items, f.queue.Offers())
	}
}

func TestChannelRequestJoinsFirst(t *testing.T) {
	f := setup(t, "", "", "")
	id := f.network(true)
	must(t, f.irc.SetJoined(id, "#lounge", false)) // A buffer that was left.
	done := make(chan struct{})
	var early []string
	go func() {
		defer close(done)
		for deadline := time.Now().Add(4 * time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
			if early = append(early, f.wire.take()...); len(early) > 0 {
				break
			}
		}
		// Nothing else may be sent until the server confirms.
		time.Sleep(30 * time.Millisecond)
		early = append(early, f.wire.take()...)
		f.irc.SetJoined(id, "#Lounge", true)
	}()
	got := call[channelRequestResult](f, "POST", channelRequestPath, fmt.Sprintf(`{"networkId":%q,"requestChannel":"#Lounge","command":"!get x.mkv"}`, id))
	<-done
	if !slices.Equal(early, []string{"JOIN #Lounge"}) || got.Channel != "#lounge" {
		t.Fatal(early, got)
	}
	if lines := f.wire.take(); !slices.Equal(lines, []string{"PRIVMSG #lounge :!get x.mkv"}) {
		t.Fatal(lines)
	}
}

func TestChannelRequestErrors(t *testing.T) {
	f := setup(t, "", "", "")
	id := f.network(false)
	request := func(channel, command string) string {
		return fmt.Sprintf(`{"networkId":%q,"requestChannel":%q,"command":%q}`, id, channel, command)
	}
	if got := f.request("POST", channelRequestPath, request("#a", "!get x"), "", 409); !strings.Contains(got, `"error":"Connect to irc.test first"`) {
		t.Fatal(got)
	}
	must(t, f.irc.SetStatus(id, irc.Connected))
	must(t, f.irc.SetJoined(id, "#a", true))
	for _, body := range []string{
		"", "{}", `{"requestChannel":"#a"}`, `{"command":"!get x"}`,
		request("", "!get x"), request("#", "!get x"), request("a", "!get x"), request("Bot", "!get x"), request("#a,#b", "!get x"),
		request("#a b", "!get x"), request("#a\nQUIT", "!get x"), request("#a\r", "!get x"),
		request("#a", ""), request("#a", "  "), request("#a", "!get x\nQUIT"), request("#a", "!get x\r"),
		`{"networkId":"` + id + `","requestChannel":"#a\u0000","command":"!get x"}`,
		`{"networkId":"` + id + `","requestChannel":"#a","command":"!get\u0000x"}`,
		`{"networkId":"` + id + `","requestChannel":"#a","command":"!get x","bot":"a b"}`,
		`{"networkId":"` + id + `","requestChannel":"#a","command":"!get x","filename":"a\nb"}`,
		`{"networkId":"` + id + `","requestChannel":"#a","command":"!get x","packNumber":"1"}`,
	} {
		f.request("POST", channelRequestPath, body, "", 400)
	}
	for _, network := range []string{"", `"networkId":"x",`, `"host":"test",`} {
		f.request("POST", channelRequestPath, `{`+network+`"requestChannel":"#a","command":"!get x"}`, "", 404)
	}
	if lines := f.wire.take(); len(lines) != 0 {
		t.Fatal(lines)
	}
}
