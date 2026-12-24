package db

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"webircchat/internal/models"
)

var escapeLike = strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`)

// Common terms such as "1080p" match most of the index. Scanning packs from
// newest to oldest then finds 500 results sooner than sorting every match.
var broadSearch = 5000

// SearchOptions narrows a pack search. Empty fields match everything.
type SearchOptions struct {
	Query, Channel, Bot string
	// Channels replaces Channel with several, such as the spellings of one name.
	Channels []ChannelRef
}

type ChannelRef struct {
	NetworkID string `json:"networkId"`
	Channel   string `json:"channel"`
}

// PackFacet is one indexed combination of network, channel and bot.
type PackFacet struct {
	NetworkID, Channel, Bot string
}

func (d *DB) Search(q string) ([]models.SearchResult, error) {
	return d.SearchFiltered(SearchOptions{Query: q})
}

// packFacets jumps from one combination to the next through the index
// channel_packs_facets. SELECT DISTINCT would read an entry for every pack, and
// so would one row value comparison, which seeks by the first column only.
const packFacets = `WITH RECURSIVE facets(id) AS (
 SELECT (SELECT id FROM channel_packs WHERE channel IS NOT NULL ORDER BY channel,networkId,bot LIMIT 1)
 UNION ALL
 SELECT COALESCE(
  (SELECT n.id FROM channel_packs n WHERE n.channel=p.channel AND n.networkId=p.networkId AND n.bot>p.bot ORDER BY n.bot LIMIT 1),
  (SELECT n.id FROM channel_packs n WHERE n.channel=p.channel AND n.networkId>p.networkId ORDER BY n.networkId,n.bot LIMIT 1),
  (SELECT n.id FROM channel_packs n WHERE n.channel>p.channel ORDER BY n.channel,n.networkId,n.bot LIMIT 1))
 FROM facets f JOIN channel_packs p ON p.id=f.id
) SELECT p.networkId,p.channel,p.bot FROM facets f JOIN channel_packs p ON p.id=f.id`

func (d *DB) PackFacets() ([]PackFacet, error) {
	return list(d.reader, func(r scanner) (PackFacet, error) {
		var f PackFacet
		err := r.Scan(&f.NetworkID, &f.Channel, &f.Bot)
		return f, err
	}, packFacets)
}

// SearchFiltered runs one search per spelling, because each can read its newest
// packs from the index, and combines the results.
func (d *DB) SearchFiltered(opts SearchOptions) ([]models.SearchResult, error) {
	if len(opts.Channels) == 0 {
		return d.search(opts, nil)
	}
	networks := map[string][]any{}
	for _, c := range opts.Channels {
		networks[c.Channel] = append(networks[c.Channel], c.NetworkID)
	}
	results := []models.SearchResult{}
	for channel, ids := range networks {
		opts.Channel = channel
		found, err := d.search(opts, ids)
		if err != nil {
			return nil, err
		}
		results = append(results, found...)
	}
	slices.SortStableFunc(results, func(a, b models.SearchResult) int { return cmp.Compare(b.UpdatedAt, a.UpdatedAt) })
	return results[:min(len(results), maxResults)], nil
}

const maxResults = 500

// search returns packs whose filename, bot or channel contains every term.
// A term starting with "!" instead excludes packs that contain the rest of it.
//
// Channel matches exactly and bot ignores ASCII case.
// For the query, LIKE defines the result. Terms of three or more characters first narrow the
// candidates through the trigram index, which matches a superset of LIKE
// because it also folds non-ASCII case. Shorter terms have no trigram.
func (d *DB) search(opts SearchOptions, networks []any) ([]models.SearchResult, error) {
	var terms, phrases []string
	var args []any
	seen := map[string]bool{}
	for _, term := range strings.Fields(opts.Query) {
		if seen[term] {
			continue
		}
		seen[term] = true
		word, exclude := strings.CutPrefix(term, "!")
		if word == "" {
			word, exclude = term, false // A lone "!" is plain text.
		}
		pattern := "%" + escapeLike.Replace(word) + "%"
		condition := `(p.filename LIKE ? ESCAPE '\' OR p.bot LIKE ? ESCAPE '\' OR p.channel LIKE ? ESCAPE '\')`
		if exclude {
			condition = "NOT " + condition
		}
		terms = append(terms, condition)
		args = append(args, pattern, pattern, pattern)
		if !exclude && utf8.RuneCountInString(term) >= 3 && utf8.ValidString(term) && !strings.Contains(term, "\x00") {
			phrases = append(phrases, `"`+strings.ReplaceAll(term, `"`, `""`)+`"`)
		}
		if len(terms) == 20 {
			break
		}
	}
	if opts.Channel != "" {
		terms = append(terms, "p.channel = ?")
		args = append(args, opts.Channel)
	}
	if len(networks) > 0 {
		terms = append(terms, "p.networkId IN (?"+strings.Repeat(",?", len(networks)-1)+")")
		args = append(args, networks...)
	}
	if opts.Bot != "" {
		terms = append(terms, "p.bot = ?")
		args = append(args, opts.Bot)
	}
	from := "channel_packs p"
	if len(phrases) > 0 {
		match := strings.Join(phrases, " AND ")
		var candidates int
		err := d.reader.QueryRow("SELECT COUNT(*) FROM (SELECT 1 FROM pack_search WHERE pack_search MATCH ? LIMIT ?)", match, broadSearch).Scan(&candidates)
		if err != nil {
			return nil, err
		}
		if candidates < broadSearch {
			// CROSS JOIN makes SQLite read the index before the pack table.
			from = "pack_search f CROSS JOIN channel_packs p ON p.id=f.rowid"
			terms = append([]string{"pack_search MATCH ?"}, terms...)
			args = append([]any{match}, args...)
		}
	}
	query := `SELECT n.host,p.networkId,p.channel,p.bot,CAST(p.packNumber AS INTEGER),p.filename,p.sizeText,CAST(p.sizeBytes AS INTEGER),COALESCE(CAST(p.updatedAt AS INTEGER),0)
 FROM ` + from + " CROSS JOIN networks n ON n.id=p.networkId"
	if len(terms) > 0 {
		query += " WHERE " + strings.Join(terms, " AND ")
	}
	return list(d.reader, func(r scanner) (models.SearchResult, error) {
		s := models.SearchResult{Source: "local"}
		err := r.Scan(&s.Host, &s.NetworkID, &s.Channel, &s.Bot, &s.PackNumber, &s.Filename, &s.Size, &s.SizeBytes, &s.UpdatedAt)
		return s, err
	}, fmt.Sprintf("%s ORDER BY p.updatedAt DESC LIMIT %d", query, maxResults), args...)
}
