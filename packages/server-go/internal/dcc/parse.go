// Package dcc receives files over DCC SEND, SSEND and reverse (passive) SEND.
package dcc

import (
	"context"
	"encoding/binary"
	"errors"
	"net/netip"
	"path"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"webircchat/internal/fsutil"
	"webircchat/internal/models"
)

// Offer describes a file a bot wants to send. Port 0 asks us to listen instead,
// and Token then identifies the transfer.
type Offer = models.PendingDccOffer

var unsafeName = regexp.MustCompile(`[\x00-\x1f\x7f"<>:|?*]`)

// SanitizeFilename returns a name that cannot leave its directory. It drops
// trailing dots, because Windows and SMB shares refuse or change such names.
func SanitizeFilename(name string) (string, error) {
	base := path.Base(strings.ReplaceAll(name, `\`, "/"))
	base = strings.TrimLeftFunc(unsafeName.ReplaceAllString(base, ""), unicode.IsSpace)
	base = strings.TrimRightFunc(base, func(r rune) bool { return r == '.' || unicode.IsSpace(r) })
	// 230 bytes leaves room for a " (1)" suffix.
	if base == "" || base == "/" || len(base) > 230 {
		return "", errors.New("Invalid filename")
	}
	return base, nil
}

var (
	message = regexp.MustCompile(`(?i)^(?:DCC )?(SSEND|SEND|ACCEPT) (?:"([^"]+)"|(\S+))\s+(.+)$`)
	digits  = regexp.MustCompile(`^\d+$`)
)

func address(s string) (string, error) {
	if ip, err := netip.ParseAddr(s); err == nil {
		return ip.String(), nil
	}
	n, err := strconv.ParseUint(s, 10, 32)
	if err != nil || !digits.MatchString(s) {
		return "", errors.New("Invalid IP")
	}
	var ip [4]byte
	binary.BigEndian.PutUint32(ip[:], uint32(n))
	return netip.AddrFrom4(ip).String(), nil
}

// ParseDcc reads the payload of a DCC CTCP. For ACCEPT it returns accept, and
// TotalBytes holds the position the bot will resume from.
func ParseDcc(networkID, bot, text string) (o Offer, accept bool, err error) {
	m := message.FindStringSubmatch(strings.ReplaceAll(text, "\x01", ""))
	if m == nil {
		return o, false, errors.New("Malformed DCC")
	}
	o = Offer{NetworkID: networkID, Bot: bot}
	if o.Filename, err = SanitizeFilename(m[2] + m[3]); err != nil {
		return o, false, err
	}
	accept = strings.EqualFold(m[1], "ACCEPT")
	o.SSL = strings.EqualFold(m[1], "SSEND")
	args := strings.Fields(m[4])
	if !accept {
		if o.IP, err = address(args[0]); err != nil {
			return o, false, err
		}
		args = args[1:]
	}
	invalid := errors.New("Invalid DCC parameters")
	if len(args) < 1 || len(args) > 3 {
		return o, false, invalid
	}
	port, err := strconv.ParseUint(args[0], 10, 16)
	if err != nil {
		return o, false, invalid
	}
	o.Port = int(port)
	if len(args) > 1 {
		size, err := strconv.ParseInt(args[1], 10, 64)
		if err != nil || size < 0 || size > 1<<53-1 {
			return o, false, invalid
		}
		o.TotalBytes = &size
	}
	if len(args) > 2 {
		o.Token = args[2]
	}
	if port == 0 && o.Token == "" {
		return o, false, invalid
	}
	return o, accept, nil
}

// FinishFile moves a complete file to dir under a name that is still free.
func FinishFile(ctx context.Context, source, dir, name string) (string, error) {
	name, err := SanitizeFilename(name)
	if err != nil {
		return "", err
	}
	return fsutil.Publish(ctx, source, dir, name)
}

func quote(name string) string {
	if strings.Contains(name, " ") {
		return `"` + name + `"`
	}
	return name
}

// makeAck encodes the received byte count. Files over 4 GiB use 8 bytes.
func makeAck(total *int64, received int64) []byte {
	if total != nil && *total > 1<<32-1 {
		return binary.BigEndian.AppendUint64(nil, uint64(received))
	}
	return binary.BigEndian.AppendUint32(nil, uint32(received))
}
