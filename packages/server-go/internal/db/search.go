package db

import (
	"strings"
	"unicode/utf8"

	"webircchat/internal/models"
)

var escapeLike = strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`)

// Common terms such as "1080p" match most of the index. Scanning packs from
// newest to oldest then finds 500 results sooner than sorting every match.
var broadSearch = 5000

// Search returns packs whose filename, bot or channel contains every term.
//
// LIKE defines the result. Terms of three or more characters first narrow the
// candidates through the trigram index, which matches a superset of LIKE
// because it also folds non-ASCII case. Shorter terms have no trigram.
func (d *DB) Search(q string) ([]models.SearchResult, error) {
	var terms, phrases []string
	var args []any
	seen := map[string]bool{}
	for _, term := range strings.Fields(q) {
		if seen[term] {
			continue
		}
		seen[term] = true
		pattern := "%" + escapeLike.Replace(term) + "%"
		terms = append(terms, `(p.filename LIKE ? ESCAPE '\' OR p.bot LIKE ? ESCAPE '\' OR p.channel LIKE ? ESCAPE '\')`)
		args = append(args, pattern, pattern, pattern)
		if utf8.RuneCountInString(term) >= 3 && utf8.ValidString(term) && !strings.Contains(term, "\x00") {
			phrases = append(phrases, `"`+strings.ReplaceAll(term, `"`, `""`)+`"`)
		}
		if len(terms) == 20 {
			break
		}
	}
	from := "channel_packs p"
	if len(phrases) > 0 {
		match := strings.Join(phrases, " AND ")
		var candidates int
		err := d.sql.QueryRow("SELECT COUNT(*) FROM (SELECT 1 FROM pack_search WHERE pack_search MATCH ? LIMIT ?)", match, broadSearch).Scan(&candidates)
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
	query := `SELECT n.host,p.networkId,p.channel,p.bot,CAST(p.packNumber AS INTEGER),p.filename,p.sizeText,CAST(p.sizeBytes AS INTEGER)
 FROM ` + from + " CROSS JOIN networks n ON n.id=p.networkId"
	if len(terms) > 0 {
		query += " WHERE " + strings.Join(terms, " AND ")
	}
	return list(d.sql, func(r scanner) (models.SearchResult, error) {
		s := models.SearchResult{Source: "local"}
		err := r.Scan(&s.Host, &s.NetworkID, &s.Channel, &s.Bot, &s.PackNumber, &s.Filename, &s.Size, &s.SizeBytes)
		return s, err
	}, query+" ORDER BY p.updatedAt DESC LIMIT 500", args...)
}
