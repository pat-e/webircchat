package irc

import (
	"errors"
	"strconv"
	"strings"

	"webircchat/internal/config"
)

var errArgument = errors.New("Missing or invalid argument")

// Send runs a slash command or sends text to the target.
func (s *Store) Send(id, target, text string) error {
	if !config.Atom(target) || !config.Line(text) {
		return errors.New("invalid message")
	}
	state, err := s.State(id)
	if err != nil {
		return err
	}
	cmd, body := "say", text
	if strings.HasPrefix(text, "/") {
		cmd, body, _ = strings.Cut(text[1:], " ")
		cmd = strings.ToLower(cmd)
		body = strings.TrimLeft(body, " ")
	}
	first, rest, _ := strings.Cut(body, " ")
	rest = strings.TrimLeft(rest, " ")

	switch cmd {
	case "clear":
		return s.clear(id, target)
	case "query":
		if !config.Atom(first) {
			return errArgument
		}
		s.open(id, first)
		if rest == "" {
			return nil
		}
	case "xdcc":
		if s.Request == nil {
			return errors.New("XDCC queue unavailable")
		}
		pack, err := strconv.Atoi(strings.TrimPrefix(strings.TrimSpace(rest), "#"))
		if err != nil {
			return errors.New("Invalid pack")
		}
		channel := ""
		if isChannel(target) {
			channel = target
		}
		return s.Request(id, channel, first, pack)
	}
	if state.Status != Connected {
		return errDisconnected
	}

	// Commands that take an optional channel default to the current buffer.
	name, args := target, body
	if isChannel(first) {
		name, args = first, rest
	}
	trailing := func(line, text string) string {
		if text == "" {
			return line
		}
		return line + " :" + text
	}
	switch cmd {
	case "join", "nick", "whois":
		if !config.Atom(first) {
			return errArgument
		}
		line := strings.ToUpper(cmd) + " " + first
		if key, _, _ := strings.Cut(rest, " "); cmd == "join" && key != "" {
			line += " " + key
		}
		return s.write(id, line)
	case "part":
		if err := s.write(id, trailing("PART "+name, args)); err != nil || !isChannel(name) {
			return err
		}
		return s.SetJoined(id, name, false)
	case "list":
		s.push("channel_list", map[string]any{"networkId": id, "status": "loading", "channels": []any{}})
		return s.write(id, strings.TrimSpace("LIST "+body))
	case "raw":
		if body == "" {
			return errArgument
		}
		return s.write(id, body)
	case "topic":
		return s.write(id, trailing("TOPIC "+name, args))
	case "kick":
		nick, reason, _ := strings.Cut(args, " ")
		if !config.Atom(nick) {
			return errArgument
		}
		return s.write(id, trailing("KICK "+name+" "+nick, reason))
	case "mode":
		if strings.HasPrefix(first, "+") || strings.HasPrefix(first, "-") {
			body = target + " " + body
		}
		return s.write(id, strings.TrimSpace("MODE "+body))
	case "me":
		return s.say(id, target, "action", state.Nick, body)
	case "notice", "msg", "query":
		if !config.Atom(first) || rest == "" {
			return errArgument
		}
		kind := "privmsg"
		if cmd == "notice" {
			kind = "notice"
		}
		return s.say(id, first, kind, state.Nick, rest)
	case "say":
		if body == "" {
			return errArgument
		}
		return s.say(id, target, "privmsg", state.Nick, body)
	}
	return errors.New("Unknown command")
}

func (s *Store) say(id, target, kind, nick, text string) error {
	line := "PRIVMSG " + target + " :" + text
	switch kind {
	case "notice":
		line = "NOTICE " + target + " :" + text
	case "action":
		line = "PRIVMSG " + target + " :\x01ACTION " + text + "\x01"
	}
	if err := s.write(id, line); err != nil {
		return err
	}
	return s.logOwn(id, target, kind, nick, text)
}

func (s *Store) open(id, target string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if n := s.networks[id]; n != nil {
		s.publish(id, *n.buffer(target))
	}
}

func (s *Store) clear(id, target string) error {
	// Save pending messages first so they cannot reappear after the delete.
	if err := s.batch.Flush(); err != nil {
		return err
	}
	if err := s.db.ClearMessages(id, target); err != nil {
		return err
	}
	if err := s.MarkRead(id, target); err != nil {
		return err
	}
	s.push("cleared", map[string]string{"networkId": id, "target": target})
	return nil
}
