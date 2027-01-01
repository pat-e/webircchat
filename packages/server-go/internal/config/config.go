package config

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"webircchat/internal/models"
)

type Config struct {
	Port, History                                    int
	Host, BasePath, Username, Password, ExternalAuth string
	ConfigDir, DownloadDir, IncompleteDir            string
	ChatlogDir, DebugLogDir                          string
	// DBCacheMB is the page cache of the database writer. Zero selects the default.
	DBCacheMB int
	// MaxPacks limits the pack index. Zero means no limit.
	MaxPacks int
	Defaults models.Settings
}

const (
	defaultMaxPacks = 2_000_000
	minMaxPacks     = 1000
)

func number(s string) (int, error) {
	n, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil || float64(int(n)) != n {
		return 0, errors.New("expected integer")
	}
	return int(n), nil
}

func Load() (Config, error) {
	env := os.Getenv
	var c Config
	c.Host = cmp.Or(env("HOST"), "0.0.0.0")
	if path := strings.Trim(env("BASE_PATH"), "/"); path != "" {
		c.BasePath = "/" + path
	}
	c.Username = strings.TrimSpace(cmp.Or(env("AUTH_USERNAME"), env("WEBIRC_USERNAME")))
	c.Password = cmp.Or(env("AUTH_PASSWORD"), env("WEBIRC_PASSWORD"))
	c.ExternalAuth = strings.TrimSpace(env("EXTERNAL_AUTH"))
	base := "./data"
	if env("NODE_ENV") == "production" {
		base = "/"
	}
	for _, dir := range []struct {
		key, path string
		dst       *string
	}{
		{"CONFIG_DIR", "config", &c.ConfigDir},
		{"DOWNLOAD_DIR", "irc/downloads", &c.DownloadDir},
		{"INCOMPLETE_DIR", "irc/incomplete", &c.IncompleteDir},
	} {
		path, err := filepath.Abs(cmp.Or(env(dir.key), filepath.Join(base, dir.path)))
		if err != nil {
			return c, err
		}
		*dir.dst = path
	}
	// Chatlogs sit beside the downloads unless configured, on the same mount.
	chatlogs, err := filepath.Abs(cmp.Or(env("CHATLOG_DIR"), filepath.Join(filepath.Dir(c.DownloadDir), "chatlogs")))
	if err != nil {
		return c, err
	}
	c.ChatlogDir = chatlogs
	c.DebugLogDir, err = filepath.Abs(cmp.Or(env("DEBUG_LOG_DIR"), filepath.Dir(c.DownloadDir)))
	if err != nil {
		return c, err
	}
	s := &c.Defaults
	s.SettingsFields = models.SettingsFields{
		MaxConcurrentDownloads: 2, MaxPerBot: 1, AutoAcceptPolicy: "requested_only", AutoCloseBotChats: true,
		PublicIP: env("DCC_PUBLIC_IP"), RetryCount: 3, RequestTimeoutSec: 90,
		DefaultRealname:          "WebIRC",
		ChatlogAutoExportOnClear: true, ChatlogExcludeAnnounces: true, ChatlogArchivePruned: true,
		ChatRetentionIncludeArchives: false,
		PackSnapshotEnabled:          true, PackSnapshotTime: "04:10",
	}
	// WEBIRCCHAT_DB_WARMUP is deprecated and has no effect, because the pack index
	// is no longer in the database. Any value is fine.
	if value := env("WEBIRCCHAT_DB_CACHE_MB"); value != "" {
		if c.DBCacheMB, err = number(value); err != nil || c.DBCacheMB < 1 {
			return c, errors.New("invalid WEBIRCCHAT_DB_CACHE_MB")
		}
	}
	c.MaxPacks = defaultMaxPacks
	if value := env("WEBIRCCHAT_MAX_PACKS"); value != "" {
		if c.MaxPacks, err = number(value); err != nil || c.MaxPacks != 0 && c.MaxPacks < minMaxPacks {
			return c, fmt.Errorf("invalid WEBIRCCHAT_MAX_PACKS: use 0 for no limit, or at least %d", minMaxPacks)
		}
	}
	switch strings.ToLower(env("DCC_PASSIVE_ENABLED")) {
	case "true", "1", "yes":
		s.PassiveDccEnabled = true
	}
	for _, item := range []struct {
		key, fallback string
		dst           *int
	}{
		{"PORT", "9000", &c.Port},
		{"HISTORY_LIMIT", "2000", &c.History},
		{"DCC_PASSIVE_PORT_MIN", "50000", &s.PassivePortMin},
		{"DCC_PASSIVE_PORT_MAX", "50020", &s.PassivePortMax},
	} {
		n, err := number(cmp.Or(env(item.key), item.fallback))
		if err != nil || n < 1 || (item.key != "HISTORY_LIMIT" && n > 65535) {
			return c, fmt.Errorf("invalid %s", item.key)
		}
		*item.dst = n
	}
	return c, ValidateSettings(*s)
}

func RandomWirc() string { return "wirc" + strconv.Itoa(1000+rand.IntN(9000)) }

func Atom(s string) bool {
	return s != "" && !strings.ContainsFunc(s, func(r rune) bool { return r < 32 || r == ',' || unicode.IsSpace(r) || r == '\ufeff' })
}

func Line(s string) bool { return !strings.ContainsAny(s, "\r\n\x00") }

var clock = regexp.MustCompile(`^([01][0-9]|2[0-3]):[0-5][0-9]$`)

func ValidateSettings(s models.Settings) error {
	if s.MaxConcurrentDownloads < 1 || s.MaxPerBot < 1 || s.SpeedLimitKBps < 0 || s.RetryCount < 0 || s.RequestTimeoutSec < 1 || s.PassivePortMin < 1 || s.PassivePortMax > 65535 || s.PassivePortMin > s.PassivePortMax {
		return errors.New("invalid download settings")
	}
	if s.ChatRetentionDays < 0 || s.ChatRetentionDays > 3650 {
		return errors.New("invalid chatRetentionDays")
	}
	if s.PackMaxAgeDays < 0 || s.PackMaxAgeDays > 3650 {
		return errors.New("invalid packMaxAgeDays")
	}
	if !clock.MatchString(s.PackSnapshotTime) {
		return errors.New("invalid packSnapshotTime, expected HH:MM")
	}
	switch s.AutoAcceptPolicy {
	case "requested_only", "prompt", "all":
	default:
		return errors.New("invalid autoAcceptPolicy")
	}
	if s.PublicIP != "" {
		if ip, err := netip.ParseAddr(s.PublicIP); err != nil || !ip.Is4() {
			return errors.New("invalid publicIp")
		}
	}
	for _, v := range []string{s.DefaultNick, s.DefaultAltNick, s.DefaultUsername} {
		if v != "" && !Atom(v) {
			return errors.New("invalid default identity")
		}
	}
	for _, v := range []string{s.DefaultRealname, s.CTCPVersion, s.DefaultNickServEmail, s.DefaultNickServPassword} {
		if !Line(v) {
			return errors.New("invalid line")
		}
	}
	return nil
}

func ValidateNetwork(n models.Network) error {
	if n.Port < 1 || n.Port > 65535 || !Atom(n.Host) || !Atom(n.Nick) || !Atom(n.Username) {
		return errors.New("invalid network")
	}
	for _, ch := range n.AutoJoin {
		if !Atom(ch) {
			return errors.New("invalid autoJoin")
		}
	}
	for _, v := range append([]string{n.Name, n.AltNick, n.Realname, n.Password, n.SASLUsername, n.SASLPassword}, n.PerformCommands...) {
		if !Line(v) {
			return errors.New("invalid line")
		}
	}
	return nil
}

// Patch uses exact JSON keys. encoding/json alone accepts case variants and
// silently treats null as a no-op on non-nullable fields.
type Patch map[string]json.RawMessage

func Fields(v any) (Patch, error) {
	data, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	var p Patch
	err = json.Unmarshal(data, &p)
	return p, err
}

func (p Patch) Apply(dst any, strict bool) error {
	fields, err := Fields(dst)
	if err != nil {
		return err
	}
	for k, raw := range p {
		if _, ok := fields[k]; !ok {
			if strict {
				return fmt.Errorf("unknown field %s", k)
			}
			continue
		}
		if string(raw) == "null" {
			return fmt.Errorf("invalid %s", k)
		}
		switch k {
		case "port", "passivePortMin", "passivePortMax":
			var str string
			if json.Unmarshal(raw, &str) == nil {
				n, err := number(str)
				if err != nil {
					return fmt.Errorf("invalid %s", k)
				}
				raw = json.RawMessage(strconv.Itoa(n))
			}
		case "autoJoin", "performCommands", "networkOrder", "keepUnread", "hidden":
			var values []*string
			if json.Unmarshal(raw, &values) != nil {
				return fmt.Errorf("invalid %s", k)
			}
			for _, v := range values {
				if v == nil {
					return fmt.Errorf("invalid %s", k)
				}
			}
		}
		fields[k] = raw
	}
	data, err := json.Marshal(fields)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, dst)
}
