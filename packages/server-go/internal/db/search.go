package db

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"strings"
	"unicode/utf8"

	"webircchat/internal/models"
)

var escapeLike = strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`)

const maxResults = 500

// These choose the cheapest way to find the newest results. What counts is how
// many packs are read, because each is a separate disk seek if it is not cached.
var (
	// Up to this many candidates are all read and then sorted.
	sortedPacks = 1000
	// If a term is in at least one of this many packs, the newest recentPacks
	// probably include enough matches.
	commonTerm  = 4
	recentPacks = 4000
)

// SearchOptions narrows a pack search. Empty fields match everything.
type SearchOptions struct {
	Query, Channel, Bot string
	// Channels replaces Channel with several, such as the spellings of one name.
	Channels []ChannelRef
	// Hidden packs, such as those of bots that are offline, do not use up the
	// result limit.
	Hidden []PackFacet
}

type ChannelRef struct {
	NetworkID string `json:"networkId"`
	Channel   string `json:"channel"`
}

// PackFacet is one indexed combination of network, channel and bot.
type PackFacet struct {
	NetworkID, Channel, Bot string
	Packs                   int
}

func (d *DB) Search(q string) ([]models.SearchResult, error) {
	return d.SearchFiltered(context.Background(), SearchOptions{Query: q})
}

func (d *DB) PackFacets(ctx context.Context) ([]PackFacet, error) {
	return listContext(ctx, d.searcher, func(r scanner) (PackFacet, error) {
		var f PackFacet
		err := r.Scan(&f.NetworkID, &f.Channel, &f.Bot, &f.Packs)
		return f, err
	}, "SELECT networkId,channel,bot,n FROM pack_facets ORDER BY channel,networkId,bot")
}

// SearchFiltered runs one search per spelling, because each can read its newest
// packs from the index, and combines the results. It stops when ctx ends.
func (d *DB) SearchFiltered(ctx context.Context, opts SearchOptions) ([]models.SearchResult, error) {
	if len(opts.Channels) == 0 {
		return d.search(ctx, opts, nil)
	}
	networks := map[string][]any{}
	for _, c := range opts.Channels {
		networks[c.Channel] = append(networks[c.Channel], c.NetworkID)
	}
	results := []models.SearchResult{}
	for channel, ids := range networks {
		opts.Channel = channel
		found, err := d.search(ctx, opts, ids)
		if err != nil {
			return nil, err
		}
		results = append(results, found...)
	}
	slices.SortStableFunc(results, func(a, b models.SearchResult) int { return cmp.Compare(b.UpdatedAt, a.UpdatedAt) })
	return results[:min(len(results), maxResults)], nil
}

// phrase quotes text for the search index. It is empty if the index cannot
// find the text, because it is shorter than a trigram or not plain UTF-8.
func phrase(text string) string {
	if utf8.RuneCountInString(text) < 3 || !utf8.ValidString(text) || strings.Contains(text, "\x00") {
		return ""
	}
	return `"` + strings.ReplaceAll(text, `"`, `""`) + `"`
}

// search returns packs whose filename, bot or channel contains every term.
// A term starting with "!" instead excludes packs that contain the rest of it.
//
// Channel matches exactly and bot ignores ASCII case.
// For the query, LIKE defines the result. Terms of three or more characters first narrow the
// candidates through the trigram index, which matches a superset of LIKE
// because it also folds non-ASCII case. Shorter terms have no trigram, so they
// only filter the candidates of the others.
func (d *DB) search(ctx context.Context, opts SearchOptions, networks []any) ([]models.SearchResult, error) {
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
		if quoted := phrase(term); quoted != "" && !exclude {
			phrases = append(phrases, quoted)
		}
		if len(terms) == 20 {
			break
		}
	}
	words := len(terms)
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
	filtered := len(terms) > words
	if len(opts.Hidden) > 0 {
		keys := make([]string, len(opts.Hidden))
		for i, f := range opts.Hidden {
			keys[i] = f.NetworkID + "\n" + f.Channel + "\n" + foldASCII(f.Bot)
		}
		hidden, err := json.Marshal(keys)
		if err != nil {
			return nil, err
		}
		terms = append(terms, "p.networkId||char(10)||p.channel||char(10)||lower(p.bot) NOT IN (SELECT value FROM json_each(?))")
		args = append(args, string(hidden))
	}
	run := func(packs, condition string, first ...any) ([]models.SearchResult, error) {
		where := slices.Clone(terms)
		if condition != "" {
			where = append([]string{condition}, terms...)
		}
		query := `SELECT n.host,p.networkId,p.channel,p.bot,CAST(p.packNumber AS INTEGER),p.filename,p.sizeText,CAST(p.sizeBytes AS INTEGER),COALESCE(CAST(p.updatedAt AS INTEGER),0) updated
 FROM ` + packs + " CROSS JOIN networks n ON n.id=p.networkId"
		if len(where) > 0 {
			query += " WHERE " + strings.Join(where, " AND ")
		}
		// The driver can interrupt a query only until its first row. The outer
		// sort makes SQLite find all rows before it returns that one.
		query = "SELECT * FROM (" + query + " ORDER BY p.updatedAt DESC LIMIT ?) ORDER BY +updated DESC"
		return listContext(ctx, d.searcher, func(r scanner) (models.SearchResult, error) {
			s := models.SearchResult{Source: "local"}
			err := r.Scan(&s.Host, &s.NetworkID, &s.Channel, &s.Bot, &s.PackNumber, &s.Filename, &s.Size, &s.SizeBytes, &s.UpdatedAt)
			return s, err
		}, query, slices.Concat(first, args, []any{maxResults})...)
	}
	if words == 0 {
		return run("channel_packs p", "")
	}
	match := strings.Join(phrases, " AND ")
	common := match == ""
	if match != "" {
		total, err := d.packCount(ctx)
		if err != nil {
			return nil, err
		}
		many := max(sortedPacks+1, total/commonTerm)
		var candidates int
		if err = d.searcher.QueryRowContext(ctx, "SELECT COUNT(*) FROM (SELECT 1 FROM pack_search WHERE pack_search MATCH ? LIMIT ?)", match, many).Scan(&candidates); err != nil {
			return nil, err
		}
		if candidates <= sortedPacks {
			// CROSS JOIN makes SQLite read the index before the pack table.
			return run("pack_search f CROSS JOIN channel_packs p ON p.id=f.rowid", "pack_search MATCH ?", match)
		}
		common = candidates >= many
	}
	if common {
		found, err := run("channel_packs p", "p.updatedAt >= (SELECT updatedAt FROM channel_packs ORDER BY updatedAt DESC LIMIT 1 OFFSET ?)", recentPacks)
		if err != nil || len(found) == maxResults {
			return found, err
		}
	}
	if match != "" {
		// Walk from the newest pack to the oldest in an index that holds only
		// updatedAt and the ID, and read just the candidates from the table. The
		// unary plus keeps SQLite from looking up all candidates by ID.
		return run("channel_packs p", "+p.id IN (SELECT rowid FROM pack_search WHERE pack_search MATCH ?)", match)
	}
	if filtered {
		return run("channel_packs p", "")
	}
	// Reading the whole table in order is faster than seeking to each pack.
	return run("channel_packs p NOT INDEXED", "")
}
