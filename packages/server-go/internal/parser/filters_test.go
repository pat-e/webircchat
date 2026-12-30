package parser

import (
	"encoding/json"
	"os"
	"testing"

	"webircchat/internal/models"
)

// The client's tests run the same cases.
func TestCustomFilters(t *testing.T) {
	data, err := os.ReadFile("../../../shared/custom-filters.cases.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Name, Content string
		Count         int
		Messages      []struct {
			models.Message
			Want bool
		}
	}
	if err = json.Unmarshal(data, &cases); err != nil || len(cases) == 0 {
		t.Fatal(len(cases), err)
	}
	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			f := ParseCustomFilters(c.Content)
			if f.Count() != c.Count {
				t.Errorf("got %d rules, want %d", f.Count(), c.Count)
			}
			for _, m := range c.Messages {
				if got := f.Match(m.Message); got != m.Want {
					t.Errorf("%+v: got %t", m.Message, got)
				}
			}
		})
	}
	var none *CustomFilters
	if none.Count() != 0 || none.Match(models.Message{Target: "#a", Type: "privmsg", Text: "text"}) {
		t.Error("nil matches")
	}
}
