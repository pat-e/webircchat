package models

import "testing"

func TestCTCPVersion(t *testing.T) {
	for version, want := range map[string]string{
		"v1.3.2": "1.3", "1.4.0": "1.4", "v2.0.0": "2.0", "1.10": "1.10", " v1.4.0-rc.1\n": "1.4",
		"": "1.3", "latest": "1.3", "v2": "1.3", "1.4x": "1.3", "v1.4.0\r\nQUIT": "1.3",
	} {
		if got := ctcpVersion(version); got != "WebIRCChat "+want {
			t.Errorf("%q: %q", version, got)
		}
	}
	if DefaultCTCPVersion != ctcpVersion(AppVersion) {
		t.Error(DefaultCTCPVersion)
	}
}
