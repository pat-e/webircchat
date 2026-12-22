package models

import (
	"encoding/json"
	"testing"
)

func TestPublicFields(t *testing.T) {
	network := Network{Password: "private", SASLPassword: "private", PerformCommands: []string{"private"}}
	settings := Settings{DefaultNickServPassword: "private"}
	for _, v := range []any{network.PublicNetwork, settings.Public()} {
		data, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		var fields map[string]any
		if err = json.Unmarshal(data, &fields); err != nil {
			t.Fatal(err)
		}
		for _, key := range []string{"password", "saslPassword", "performCommands", "defaultNickServPassword"} {
			if _, ok := fields[key]; ok {
				t.Errorf("%s in %s", key, data)
			}
		}
	}
}
func TestTransferNullsAndNames(t *testing.T) {
	data, err := json.Marshal(Transfer{NetworkID: "abc", AutoResume: true})
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]any
	if err = json.Unmarshal(data, &fields); err != nil {
		t.Fatal(err)
	}
	if fields["networkId"] != "abc" || fields["autoResume"] != true {
		t.Fatal(string(data))
	}
	for _, key := range []string{"totalBytes", "mode", "queuePosition", "error", "localPath", "incompletePath", "etaSeconds", "completedAt"} {
		if v, ok := fields[key]; !ok || v != nil {
			t.Errorf("%s must be null in %s", key, data)
		}
	}
}
