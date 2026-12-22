package irc

import (
	"cmp"
	"encoding/base64"
	"math/rand/v2"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ergochat/irc-go/ircmsg"

	"webircchat/internal/alerts"
	"webircchat/internal/config"
	"webircchat/internal/models"
)

func (c *connection) register() error {
	if c.SASLEnabled {
		c.saslUser, c.saslPass = c.SASLUsername, c.SASLPassword
		if c.SASLUseNickServ {
			c.saslUser = c.Nick
			c.saslPass = cmp.Or(c.db.Settings().DefaultNickServPassword, c.SASLPassword, c.Password)
		}
	}
	if c.saslUser != "" && c.saslPass != "" {
		c.capState = "ls"
		c.capDeadline = time.Now().Add(20 * time.Second)
		if err := c.send("CAP LS 302"); err != nil {
			return err
		}
	}
	if c.Password != "" {
		pass := c.Password
		if strings.Contains(pass, " ") || strings.HasPrefix(pass, ":") {
			pass = ":" + pass
		}
		if err := c.send("PASS " + pass); err != nil {
			return err
		}
	}
	if err := c.send("NICK " + c.nick); err != nil {
		return err
	}
	return c.send("USER " + c.Username + " 0 * :" + c.Realname)
}

func (c *connection) endCAP() error {
	if c.capState == "" {
		return nil
	}
	c.capState = ""
	return c.send("CAP END")
}

func (c *connection) capability(m ircmsg.Message) error {
	p := m.Params
	if c.capState == "" || len(p) < 3 {
		return nil
	}
	caps := strings.Fields(strings.ToLower(p[len(p)-1]))
	switch strings.ToUpper(p[1]) {
	case "LS":
		if c.capState != "ls" {
			return nil
		}
		for _, cap := range caps {
			name, mechanisms, _ := strings.Cut(cap, "=")
			if name == "sasl" && (mechanisms == "" || slices.Contains(strings.Split(mechanisms, ","), "plain")) {
				c.saslAvailable = true
			}
		}
		if len(p) > 3 && p[2] == "*" {
			return nil
		}
		if !c.saslAvailable {
			return c.endCAP()
		}
		c.capState = "req"
		return c.send("CAP REQ :sasl")
	case "ACK":
		if c.capState != "req" {
			return nil
		}
		if !slices.Contains(caps, "sasl") {
			return c.endCAP()
		}
		c.capState = "challenge"
		return c.send("AUTHENTICATE PLAIN")
	case "NAK":
		return c.endCAP()
	}
	return nil
}

func (c *connection) authenticate(challenge string) error {
	if c.capState != "challenge" {
		return nil
	}
	if challenge != "+" {
		return c.endCAP()
	}
	c.capState = "result"
	// Match v1 by sending the account as both the authorization and authentication identity.
	data := base64.StdEncoding.EncodeToString([]byte(c.saslUser + "\x00" + c.saslUser + "\x00" + c.saslPass))
	// A final 400-byte chunk needs an explicit terminator.
	for len(data) >= 400 {
		if err := c.send("AUTHENTICATE " + data[:400]); err != nil {
			return err
		}
		data = data[400:]
	}
	return c.send("AUTHENTICATE " + cmp.Or(data, "+"))
}

var (
	invalidNick     = regexp.MustCompile(`[^A-Za-z0-9_-]`)
	identifyCommand = regexp.MustCompile(`(?i)\b(?:nickserv|ns)\b.*\bidentify\b`)
)

func (c *connection) fallback() error {
	if c.fallbacks >= 2 {
		return nil
	}
	c.fallbacks++
	if c.fallbacks == 1 && config.Atom(c.AltNick) && !strings.EqualFold(c.nick, c.AltNick) {
		c.nick = c.AltNick
	} else {
		base := cmp.Or(invalidNick.ReplaceAllString(c.nick, ""), "user")
		c.nick = base[:min(len(base), 12)] + strconv.Itoa(10+rand.IntN(90))
	}
	return c.send("NICK " + c.nick)
}

func (c *connection) welcome(nick string) error {
	if c.registered {
		return nil
	}
	c.registered = true
	c.capState = ""
	c.connectedAt = time.Now()
	c.nick = nick
	c.resolve("connection", "Connected")
	s := c.Store
	s.mu.Lock()
	n := s.networks[c.ID]
	n.Nick, n.Identified = nick, c.identified
	s.mu.Unlock()
	if err := s.SetStatus(c.ID, Connected); err != nil {
		return err
	}
	s.session.Update(c.ID, true, "", false)
	current, err := s.db.Network(c.ID)
	if err != nil {
		return err
	}
	wait := false
	for _, cmd := range current.PerformCommands {
		if identifyCommand.MatchString(cmd) {
			if c.identified {
				continue
			}
			wait = true
		}
		if strings.HasPrefix(cmd, "/") {
			err = s.Send(c.ID, models.Status, cmd)
		} else {
			err = c.Write(c.ID, cmd)
		}
		if err != nil {
			c.log(models.Status, "error", "", "Perform command failed: "+err.Error())
		}
	}
	_, _, restored := s.session.Get(c.ID)
	for _, ch := range slices.Concat(current.AutoJoin, restored, c.queued(c.ID)) {
		c.addJoin(ch)
	}
	if wait && len(c.joins) > 0 {
		c.joinAt = time.Now().Add(4 * time.Second)
	} else {
		c.flushJoins()
	}
	if c.hooks.Tick != nil {
		c.hooks.Tick()
	}
	return nil
}

func (c *connection) addJoin(ch string) {
	if isChannel(ch) && config.Atom(ch) && !slices.ContainsFunc(c.joins, func(v string) bool { return strings.EqualFold(ch, v) }) {
		c.joins = append(c.joins, ch)
	}
}

func (c *connection) flushJoins() {
	c.joinAt = time.Time{}
	for _, ch := range c.joins {
		if err := c.Join(c.ID, ch); err != nil {
			c.log(models.Status, "error", "", "Cannot join "+ch+": "+err.Error())
		}
	}
	c.joins = nil
}

func (c *connection) resolve(category, note string) {
	c.alerts.ResolveMatching(func(a alerts.Details) bool { return a.NetworkID == c.ID && a.Category == category }, note)
}

func (c *connection) identify(identified bool) {
	if identified {
		if c.awaiting {
			return
		}
		c.submitted = false
		c.resolve("nickserv", "Identified with NickServ")
		c.flushJoins()
	}
	c.identified = identified
	s := c.Store
	s.mu.Lock()
	defer s.mu.Unlock()
	n := s.networks[c.ID]
	if n.Identified != identified {
		n.Identified = identified
		s.push("network_state", n.NetworkState)
	}
}

var (
	controls      = regexp.MustCompile(`\x03\d{0,2}(?:,\d{1,2})?|[\x00-\x1f]`)
	wrongPassword = regexp.MustCompile(`(?i)\b(?:password (?:is )?(?:incorrect|invalid|wrong)|(?:incorrect|invalid|wrong) password|authentication failed)\b`)
	verification  = regexp.MustCompile(`(?i)\b(?:activation instructions|complete registration|not (?:yet )?(?:confirmed|verified)|to (?:confirm|verify) (?:it|your)|(?:confirmation|verification) code|emailed to you|check your e-?mail|(?:confirm|verify) your e-?mail|e-?mail (?:verification|confirmation) (?:is )?required)\b`)
	loggedOut     = regexp.MustCompile(`(?i)\b(?:no longer logged in|please choose a different nickname|this nickname is registered|is registered and protected|not registered)\b`)
	verified      = regexp.MustCompile(`(?i)\b(?:(?:has (?:now )?been|is now|successfully) (?:confirmed|verified)|confirmation successful|thank you for verifying)\b`)
	success       = regexp.MustCompile(`(?i)\b(?:you are now identified|you are already identified|password accepted|you are now logged in|now recognized|registered under your account)\b`)
	registered    = regexp.MustCompile(`(?i)\bis now registered\b|^nickname\s+\S+\s+(?:has been |is now )?registered\b`)
	needsCode     = regexp.MustCompile(`(?i)\b(?:verify|confirm|activation|code)\b`)
)

func (c *connection) nickServNotice(text string) {
	plain := controls.ReplaceAllString(text, "")
	switch {
	case wrongPassword.MatchString(plain):
		c.alerts.Raise(alerts.Details{Key: "nickserv:" + c.ID, NetworkID: c.ID, NetworkName: c.Name, Category: "nickserv", Title: "Wrong NickServ password", Message: "NickServ authentication failed."}, 0)
	case verification.MatchString(plain):
		c.awaiting = true
		c.identify(false)
	case loggedOut.MatchString(plain):
		c.awaiting = false
		c.identify(false)
	case verified.MatchString(plain):
		c.awaiting = false
		c.identify(true)
	case success.MatchString(plain) || registered.MatchString(plain) && !needsCode.MatchString(plain):
		if c.submitted {
			c.awaiting = false
		}
		c.identify(true)
	}
}

func (c *connection) outgoing(line string) {
	m, err := ircmsg.ParseLine(line)
	if err != nil {
		return
	}
	if m.Command == "LIST" {
		c.listing = true
		c.channels = nil
	}
	if m.Command == "PRIVMSG" && len(m.Params) > 1 && strings.EqualFold(m.Params[0], nickServ) {
		if fields := strings.Fields(m.Params[1]); len(fields) > 0 {
			switch strings.ToUpper(fields[0]) {
			case "VERIFY", "CONFIRM":
				c.submitted = true
			case "REGISTER":
				c.submitted = false
			}
		}
	}
}
