package queue

import (
	"cmp"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"webircchat/internal/dcc"
)

type DuplicateCheckRequest struct {
	NetworkID  string `json:"networkId"`
	Bot        string `json:"bot"`
	PackNumber int    `json:"packNumber"`
	Filename   string `json:"filename"`
}

type DuplicateCheckResult struct {
	Duplicate    bool   `json:"duplicate"`
	Filename     string `json:"filename,omitempty"`
	ExistingPath string `json:"existingPath,omitempty"`
	CompletedAt  *int64 `json:"completedAt,omitempty"`
}

// CheckDuplicate snapshots matching paths so a slow filesystem never holds the queue lock.
func (q *Queue) CheckDuplicate(req DuplicateCheckRequest) DuplicateCheckResult {
	name := req.Filename
	if name == "" && req.NetworkID != "" {
		name, _, _ = q.db.PackInfo(req.NetworkID, req.Bot, req.PackNumber)
	}
	var matches []DuplicateCheckResult
	q.mu.Lock()
	for _, t := range q.items {
		if t.Status != "completed" || t.LocalPath == nil || *t.LocalPath == "" {
			continue
		}
		samePack := t.NetworkID == req.NetworkID && strings.EqualFold(t.Bot, req.Bot) && t.PackNumber == req.PackNumber
		if samePack || (name != "" && strings.EqualFold(t.Filename, name)) {
			matches = append(matches, DuplicateCheckResult{Duplicate: true, Filename: t.Filename, ExistingPath: *t.LocalPath, CompletedAt: t.CompletedAt})
		}
	}
	q.mu.Unlock()
	timestamp := func(r DuplicateCheckResult) int64 {
		if r.CompletedAt == nil {
			return 0
		}
		return *r.CompletedAt
	}
	slices.SortFunc(matches, func(a, b DuplicateCheckResult) int {
		return cmp.Compare(timestamp(b), timestamp(a))
	})
	for _, match := range matches {
		if _, err := os.Stat(match.ExistingPath); err == nil {
			return match
		}
	}
	if safe, err := dcc.SanitizeFilename(name); err == nil {
		path := filepath.Join(q.dcc.DownloadDir, safe)
		if _, err := os.Stat(path); err == nil {
			return DuplicateCheckResult{Duplicate: true, Filename: safe, ExistingPath: path}
		}
	}
	return DuplicateCheckResult{}
}
