package models

import (
	"regexp"
	"strings"
)

const fallbackVersion = "1.3"

// AppVersion is the release tag. The Docker build sets it with -ldflags -X.
var AppVersion = fallbackVersion

// DefaultCTCPVersion is the CTCP VERSION reply while the setting is empty.
var DefaultCTCPVersion = ctcpVersion(AppVersion)

var release = regexp.MustCompile(`^v?([0-9]+\.[0-9]+)([.+-].*)?$`)

// ctcpVersion names the major.minor release of a version such as v1.3.2.
func ctcpVersion(version string) string {
	if m := release.FindStringSubmatch(strings.TrimSpace(version)); m != nil {
		return "WebIRCChat " + m[1]
	}
	return "WebIRCChat " + fallbackVersion
}

// StoredCTCPVersion turns the default that v1.2 saved literally into the empty
// value, which follows the current release.
func StoredCTCPVersion(saved string) string {
	if strings.TrimSpace(saved) == "WebIRCChat 1.2" {
		return ""
	}
	return saved
}
