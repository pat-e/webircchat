package config

import (
	"path/filepath"
	"strings"
	"testing"
)

func clearEnv(t *testing.T) {
	for _, key := range strings.Fields("NODE_ENV PORT HOST CONFIG_DIR DOWNLOAD_DIR INCOMPLETE_DIR CHATLOG_DIR DEBUG_LOG_DIR BASE_PATH HISTORY_LIMIT DCC_PASSIVE_ENABLED DCC_PUBLIC_IP DCC_PASSIVE_PORT_MIN DCC_PASSIVE_PORT_MAX WEBIRC_USERNAME WEBIRC_PASSWORD AUTH_USERNAME AUTH_PASSWORD EXTERNAL_AUTH WEBIRCCHAT_DB_WARMUP WEBIRCCHAT_DB_CACHE_MB WEBIRCCHAT_MAX_PACKS") {
		t.Setenv(key, "")
	}
}

func TestDefaults(t *testing.T) {
	clearEnv(t)
	c, err := Load()
	dir, _ := filepath.Abs("data/config")
	if err != nil || c.ConfigDir != dir || c.Host != "0.0.0.0" || c.Port != 9000 || c.History != 2000 || c.BasePath != "" || c.Defaults.PassivePortMax != 50020 || c.Defaults.CTCPVersion != "" {
		t.Fatal(c, err)
	}
	t.Setenv("NODE_ENV", "production")
	c, err = Load()
	if err != nil || c.DownloadDir != "/irc/downloads" || c.IncompleteDir != "/irc/incomplete" || c.DebugLogDir != "/irc" || c.ChatlogDir != "/irc/chatlogs" || c.ConfigDir != "/config" {
		t.Fatal(c, err)
	}
}

func TestChatlogs(t *testing.T) {
	clearEnv(t)
	dir := t.TempDir()
	t.Setenv("DOWNLOAD_DIR", filepath.Join(dir, "downloads"))
	c, err := Load()
	if err != nil || c.ChatlogDir != filepath.Join(dir, "chatlogs") {
		t.Fatal(c.ChatlogDir, err)
	}
	t.Setenv("DEBUG_LOG_DIR", filepath.Join(dir, "traces"))
	t.Setenv("CHATLOG_DIR", filepath.Join(dir, "logs"))
	c, err = Load()
	if err != nil || c.DebugLogDir != filepath.Join(dir, "traces") || c.ChatlogDir != filepath.Join(dir, "logs") {
		t.Fatal(c.ChatlogDir, err)
	}
	s := c.Defaults
	if !s.ChatlogAutoExportOnClear || !s.ChatlogExcludeAnnounces || s.ChatRetentionDays != 0 {
		t.Fatal(s)
	}
	for days, valid := range map[int]bool{-1: false, 0: true, 3650: true, 3651: false} {
		s.ChatRetentionDays = days
		if (ValidateSettings(s) == nil) != valid {
			t.Error(days)
		}
	}
}

func TestOverrides(t *testing.T) {
	clearEnv(t)
	for k, v := range map[string]string{"PORT": "1234", "HOST": "localhost", "BASE_PATH": "///chat///", "WEBIRC_USERNAME": " test ", "WEBIRC_PASSWORD": " pass ", "EXTERNAL_AUTH": " Proxy ", "DCC_PASSIVE_ENABLED": "YES", "DCC_PASSIVE_PORT_MIN": "8000", "DCC_PASSIVE_PORT_MAX": "9000", "DCC_PUBLIC_IP": "127.0.0.1", "HISTORY_LIMIT": "102"} {
		t.Setenv(k, v)
	}
	c, err := Load()
	if err != nil || c.BasePath != "/chat" || c.Port != 1234 || c.Host != "localhost" || c.Username != "test" || c.Password != " pass " || c.ExternalAuth != "Proxy" || c.History != 102 || !c.Defaults.PassiveDccEnabled || c.Defaults.PassivePortMin != 8000 || c.Defaults.PassivePortMax != 9000 || c.Defaults.PublicIP != "127.0.0.1" {
		t.Fatal(c, err)
	}
	t.Setenv("AUTH_USERNAME", " v1 ")
	t.Setenv("AUTH_PASSWORD", "password")
	c, err = Load()
	if err != nil || c.Username != "v1" || c.Password != "password" {
		t.Fatal(c, err)
	}
}

func TestInvalidConfig(t *testing.T) {
	clearEnv(t)
	for k, v := range map[string]string{"PORT": "65536", "HISTORY_LIMIT": "1.5", "DCC_PUBLIC_IP": "invalid", "DCC_PASSIVE_PORT_MAX": "1000"} {
		t.Run(k, func(t *testing.T) {
			t.Setenv(k, v)
			if _, err := Load(); err == nil {
				t.Fatal(v)
			}
		})
	}
}

func TestDatabaseOptions(t *testing.T) {
	clearEnv(t)
	if c, err := Load(); err != nil || c.DBCacheMB != 0 || c.MaxPacks != 2_000_000 {
		t.Fatal(c, err)
	}
	t.Setenv("WEBIRCCHAT_DB_WARMUP", "ignored")
	t.Setenv("WEBIRCCHAT_MAX_PACKS", "1000")
	t.Setenv("WEBIRCCHAT_DB_CACHE_MB", "64")
	if c, err := Load(); err != nil || c.DBCacheMB != 64 || c.MaxPacks != 1000 {
		t.Fatal(c, err)
	}
	for _, bad := range []string{"0", "-1", "big"} {
		t.Setenv("WEBIRCCHAT_DB_CACHE_MB", bad)
		if _, err := Load(); err == nil {
			t.Fatal(bad)
		}
	}
	t.Setenv("WEBIRCCHAT_DB_CACHE_MB", "")
	t.Setenv("WEBIRCCHAT_MAX_PACKS", "0")
	if c, err := Load(); err != nil || c.MaxPacks != 0 {
		t.Fatal(c, err)
	}
	for _, bad := range []string{"-1", "999", "1.5", "many"} {
		t.Setenv("WEBIRCCHAT_MAX_PACKS", bad)
		if _, err := Load(); err == nil {
			t.Fatal(bad)
		}
	}
}

func TestSnapshotTime(t *testing.T) {
	clearEnv(t)
	c, err := Load()
	if err != nil || !c.Defaults.PackSnapshotEnabled || c.Defaults.PackSnapshotTime != "04:10" {
		t.Fatal(c.Defaults, err)
	}
	for value, valid := range map[string]bool{"00:00": true, "19:09": true, "23:59": true, "24:00": false, "23:60": false, "4:10": false, "04:10:00": false, "0410": false, " 04:10": false, "04:10\n": false, "٠٤:١٠": false, "": false} {
		c.Defaults.PackSnapshotTime = value
		if (ValidateSettings(c.Defaults) == nil) != valid {
			t.Errorf("%q", value)
		}
	}
}

func TestPackMaxAge(t *testing.T) {
	clearEnv(t)
	c, err := Load()
	if err != nil || c.Defaults.PackMaxAgeDays != 0 {
		t.Fatal(c.Defaults, err)
	}
	for days, valid := range map[int]bool{-1: false, 0: true, 14: true, 3650: true, 3651: false} {
		c.Defaults.PackMaxAgeDays = days
		if (ValidateSettings(c.Defaults) == nil) != valid {
			t.Error(days)
		}
	}
}
