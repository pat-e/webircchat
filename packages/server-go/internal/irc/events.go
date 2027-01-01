package irc

import (
	"cmp"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ergochat/irc-go/ircmsg"

	"webircchat/internal/alerts"
	"webircchat/internal/models"
	"webircchat/internal/parser"
)

func (c *connection) handle(m ircmsg.Message) error {
	p := m.Params
	nick := m.Nick()
	last := ""
	if len(p) > 0 {
		last = p[len(p)-1]
	}
	if c.Debug.Enabled() && (m.Command == "ERROR" || len(m.Command) == 3 && (m.Command[0] == '4' || m.Command[0] == '5')) {
		c.trace("IRC", m.Command+" "+strings.Join(p, " "))
	}
	switch m.Command {
	case "PING":
		return c.send("PONG :" + last)
	case "ERROR":
		if banOrFlood.MatchString(last) {
			return pauseError(last)
		}
		return errors.New(cmp.Or(last, "IRC server closed connection"))
	case "CAP":
		return c.capability(m)
	case "AUTHENTICATE":
		return c.authenticate(last)
	case "900":
		c.identify(true)
	case "901":
		c.identify(false)
	case "903", "907":
		c.identify(true)
		return c.endCAP()
	case "902", "904", "905", "906":
		c.log(models.Status, "system", "", "SASL unavailable. Continuing without SASL.")
		return c.endCAP()
	case "ACCOUNT":
		if strings.EqualFold(nick, c.nick) {
			c.identify(last != "*")
		}
	case "001":
		if len(p) > 0 {
			return c.welcome(p[0])
		}
	case "005":
		c.support(p)
	case "JOIN", "PART", "KICK":
		if len(p) > 0 && isChannel(p[0]) && nick != "" {
			c.membership(m.Command, nick, p)
		}
	case "QUIT", "NICK":
		if nick != "" {
			c.rename(m.Command, nick, last)
		}
	case "TOPIC", "332":
		if len(p) >= 2 {
			c.topic(p[len(p)-2], nick, last)
		}
	case "353":
		if len(p) >= 4 {
			c.addNames(p[2], last)
		}
	case "366":
		if len(p) >= 2 {
			c.endNames(p[1])
		}
	case "MODE":
		if len(p) >= 2 {
			c.mode(p)
		}
	case "PRIVMSG", "NOTICE":
		if len(p) >= 2 {
			return c.message(m)
		}
	case "263":
		if len(p) > 0 {
			return c.ircError(m.Command, p[1:])
		}
	case "321":
		c.channels = []listItem{}
		c.listing = true
		c.channelList("loading", "", 0)
	case "322":
		if len(p) >= 4 && p[1] != "" && strings.IndexByte("#&+!", p[1][0]) >= 0 && len(c.channels) < 5000 {
			users, _ := strconv.Atoi(p[2])
			c.channels = append(c.channels, listItem{p[1], users, last})
		}
	case "323":
		slices.SortFunc(c.channels, func(a, b listItem) int {
			if a.Users != b.Users {
				return cmp.Compare(b.Users, a.Users)
			}
			return strings.Compare(a.Channel, b.Channel)
		})
		c.channelList("done", "", 0)
		c.channels = nil
		c.listing = false
	case "422": // ERR_NOMOTD is a normal end to registration.
		return nil
	case "311", "312", "313", "317", "318", "319", "330", "671":
		if len(p) > 1 {
			c.log(models.Status, "system", "", strings.Join(p[1:], " "))
		}
	default:
		if len(m.Command) == 3 && (m.Command[0] == '4' || m.Command[0] == '5') && len(p) > 0 {
			if m.Command == "421" && len(p) > 1 && strings.EqualFold(p[1], "CAP") {
				c.capState = ""
				return nil
			}
			return c.ircError(m.Command, p[1:])
		}
	}
	return nil
}

func (c *connection) message(m ircmsg.Message) error {
	if c.Debug.Enabled() {
		c.tracePM("IRC<-IN", m)
	}
	nick, to, text := m.Nick(), m.Params[0], m.Params[1]
	own := strings.EqualFold(nick, c.nick)
	if own && strings.EqualFold(to, nickServ) {
		return nil
	}
	kind := strings.ToLower(m.Command)
	target := to
	if !isChannel(to) {
		target = nick
		server := !strings.Contains(m.Source, "!") && (strings.Contains(nick, ".") ||
			strings.EqualFold(nick, "server") || to == "*" || strings.EqualFold(to, "AUTH"))
		if nick == "" || kind == "notice" && (strings.EqualFold(nick, "Global") || server) {
			target = models.Status
		}
	}
	direct := strings.EqualFold(to, c.nick) && nick != "" && !own
	dcc := false
	if strings.HasPrefix(text, "\x01") {
		text = strings.TrimSuffix(text[1:], "\x01")
		command, args, _ := strings.Cut(text, " ")
		command = strings.ToUpper(command)
		request := kind == "privmsg"
		kind = "ctcp"
		switch command {
		case "ACTION":
			kind = "action"
			text = args
		case "VERSION", "PING":
			if direct && request {
				response := text
				if command == "VERSION" {
					response = "VERSION " + cmp.Or(strings.TrimSpace(c.db.Settings().CTCPVersion), models.DefaultCTCPVersion)
				}
				if err := c.send("NOTICE " + nick + " :\x01" + response + "\x01"); err != nil {
					return err
				}
			}
		case "DCC":
			verb, _, ok := strings.Cut(args, " ")
			switch strings.ToUpper(verb) {
			case "SEND", "SSEND", "ACCEPT":
				dcc = direct && ok
			}
		}
	}
	if kind == "ctcp" && !dcc && !isChannel(to) {
		target = models.Status
	}
	c.log(target, kind, nick, text)
	if dcc && c.hooks.DCC != nil {
		// Log first. A small file can finish at once and close the bot's buffer,
		// which a later log entry would open again.
		c.hooks.DCC(c.ID, nick, text)
	}
	if kind == "notice" && target == models.Status {
		if c.cooldown("", text) {
			return nil
		}
		if !c.registered && banOrFlood.MatchString(text) {
			return pauseError(text)
		}
	}
	if direct && (kind == "notice" || kind == "privmsg") {
		if strings.EqualFold(nick, nickServ) {
			c.nickServNotice(text)
		}
		if c.hooks.Notice != nil {
			c.hooks.Notice(c.ID, nick, text)
		}
	}
	return nil
}

type listItem struct {
	Channel string `json:"channel"`
	Users   int    `json:"users"`
	Topic   string `json:"topic"`
}

func (c *connection) channelList(status, message string, retry int64) {
	items := c.channels
	if items == nil || status != "done" {
		items = []listItem{}
	}
	event := map[string]any{"networkId": c.ID, "status": status, "channels": items}
	if retry != 0 {
		event["message"] = message
		event["retryAt"] = retry
	}
	c.push("channel_list", event)
}

func (c *connection) cooldown(code, message string) bool {
	if !c.listing {
		return false
	}
	wait := parser.ParseWaitDurationSeconds(message)
	if wait == nil && code != "263" {
		return false
	}
	now := time.Now()
	retry := now.Add(16 * time.Second)
	if wait != nil {
		delay := time.Duration(wait.Seconds+1) * time.Second
		retry = now.Add(delay)
		if wait.Kind == "connect" && !c.connectedAt.IsZero() {
			retry = c.connectedAt.Add(delay)
			if retry.Before(now.Add(2 * time.Second)) {
				retry = now.Add(2 * time.Second)
			}
		}
	}
	c.listing = false
	c.channels = nil
	c.channelList("cooldown", message, retry.UnixMilli())
	return true
}

func (c *connection) ircError(code string, parts []string) error {
	target := ""
	if len(parts) > 1 || len(parts) == 1 && isChannel(parts[0]) {
		target, parts = parts[0], parts[1:]
	}
	reason := strings.Join(parts, ": ")
	message := cmp.Or(reason, "IRC error "+code)
	if target != "" {
		message = target + ": " + message
	}
	c.log(models.Status, "error", "", "["+code+"] "+message)
	// A 477 before identification is joined again later.
	if isChannel(target) && (code != "477" || c.joinAt.IsZero()) {
		c.joinFailed(c.ID, target, message)
	}
	if code == "451" && !c.registered || c.cooldown(code, message) {
		return nil
	}
	details := alerts.Details{
		Key:      "irc:" + c.ID + ":" + code + ":" + strings.ToLower(target),
		Category: "system", NetworkID: c.ID, NetworkName: c.Name,
		Target: target, Title: "IRC error", Message: message,
	}
	var delay time.Duration
	switch code {
	case "471", "473", "474", "475", "477":
		details.Key = "chan:" + c.ID + ":" + strings.ToLower(target)
		details.Category = "channel"
		details.Title = "Cannot join channel"
		if code == "474" && isChannel(target) {
			c.SetJoined(c.ID, target, false)
			c.session.Flush()
		}
		if code == "477" {
			if !c.joinAt.IsZero() {
				c.addJoin(target)
				return nil
			}
			details.Title = "Registration required"
			delay = 3 * time.Second
			c.push("nickserv_prompt", map[string]string{"networkId": c.ID, "channel": target, "reason": cmp.Or(reason, message)})
		}
	case "432", "433", "436":
		if !c.registered && banOrFlood.MatchString(reason) {
			return pauseError(message)
		}
		details.Category = "connection"
		details.Title = "Nick error"
	case "464":
		details.Category = "connection"
		details.Title = "Wrong server password"
	default:
		if code == "465" || !isChannel(target) && banOrFlood.MatchString(reason) {
			return pauseError(message)
		}
	}
	c.alerts.Raise(details, delay)
	if !c.registered && (code == "432" || code == "433") {
		return c.fallback()
	}
	return nil
}
