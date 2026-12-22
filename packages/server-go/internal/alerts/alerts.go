// Package alerts tracks problems that need attention until they are resolved,
// acknowledged or purged.
package alerts

import (
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"webircchat/internal/db"
	"webircchat/internal/models"
)

// Details identifies an alert. Raising the same Key again updates the active
// alert instead of adding another.
type Details struct {
	Key, Category, NetworkID, NetworkName, Target, Title, Message string
}

type pending struct {
	details Details
	timer   *time.Timer
}

type Manager struct {
	mu      sync.Mutex
	db      *db.DB
	push    models.Push
	pending map[string]*pending
}

func New(d *db.DB, push models.Push) *Manager {
	return &Manager{db: d, push: push, pending: map[string]*pending{}}
}

func (m *Manager) List() ([]models.Alert, error) { return m.db.Alerts() }

// Raise publishes an alert after the delay, unless it is resolved or cancelled
// first. Repeated calls keep the first deadline and the latest details.
func (m *Manager) Raise(details Details, delay time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if delay <= 0 {
		m.cancel(details.Key)
		m.publish(details)
		return
	}
	if p := m.pending[details.Key]; p != nil {
		p.details = details
		return
	}
	p := &pending{details: details}
	m.pending[details.Key] = p
	p.timer = time.AfterFunc(delay, func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		if m.pending[p.details.Key] == p {
			delete(m.pending, p.details.Key)
			m.publish(p.details)
		}
	})
}

func (m *Manager) CancelPending(key string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.cancel(key)
}

func (m *Manager) cancel(key string) {
	if p := m.pending[key]; p != nil {
		p.timer.Stop()
		delete(m.pending, key)
	}
}

func (m *Manager) publish(details Details) {
	if err := m.save(details); err != nil {
		slog.Error("Cannot save alert", "key", details.Key, "error", err)
	}
}

func (m *Manager) save(d Details) error {
	active, err := m.db.ActiveAlerts()
	if err != nil {
		return err
	}
	now := time.Now().UnixMilli()
	alert := models.Alert{ID: uuid.NewString(), CreatedAt: now}
	for _, a := range active {
		if a.Key == d.Key {
			alert = a
			break
		}
	}
	created := alert.Count == 0
	alert.Key, alert.Category, alert.Target = d.Key, d.Category, d.Target
	alert.NetworkID, alert.NetworkName = nil, d.NetworkName
	if d.NetworkID != "" {
		alert.NetworkID = &d.NetworkID
	}
	alert.Title, alert.Message = d.Title, d.Message
	alert.Status = "active"
	alert.Count++
	alert.UpdatedAt = now
	if err = m.db.SaveAlert(alert); err != nil {
		return err
	}
	var pruned int64
	if created {
		if pruned, err = m.db.PruneAlerts(); err != nil {
			return err
		}
	}
	m.push("alert_update", alert)
	if pruned > 0 {
		if err = m.sync(); err != nil {
			return err
		}
	}
	name := alert.NetworkName
	if name == "" {
		name = alert.Title
	}
	m.push("error", name+": "+alert.Message)
	return nil
}

func (m *Manager) sync() error {
	all, err := m.List()
	if err == nil {
		m.push("alerts_sync", all)
	}
	return err
}

func (m *Manager) ResolveByKey(key, note string) error {
	return m.ResolveMatching(func(d Details) bool { return d.Key == key }, note)
}

// ResolveMatching resolves active alerts and drops delayed ones.
func (m *Manager) ResolveMatching(matches func(Details) bool, note string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for key, p := range m.pending {
		if matches(p.details) {
			m.cancel(key)
		}
	}
	return m.finish(func(a models.Alert) bool {
		d := Details{Key: a.Key, Category: a.Category, NetworkName: a.NetworkName, Target: a.Target, Title: a.Title, Message: a.Message}
		if a.NetworkID != nil {
			d.NetworkID = *a.NetworkID
		}
		return matches(d)
	}, "resolved", note)
}

func (m *Manager) finish(matches func(models.Alert) bool, status, note string) error {
	active, err := m.db.ActiveAlerts()
	if err != nil {
		return err
	}
	now := time.Now().UnixMilli()
	for _, a := range active {
		if !matches(a) {
			continue
		}
		a.Status, a.ResolutionNote = status, &note
		a.ResolvedAt, a.UpdatedAt = &now, now
		if err = m.db.SaveAlert(a); err != nil {
			return err
		}
		m.push("alert_update", a)
	}
	return nil
}

func (m *Manager) Ack(id string) error {
	return m.acknowledge(func(a models.Alert) bool { return a.ID == id })
}

func (m *Manager) AckAll() error {
	return m.acknowledge(func(models.Alert) bool { return true })
}

func (m *Manager) acknowledge(matches func(models.Alert) bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.finish(matches, "acknowledged", "Acknowledged")
}

// Purge deletes finished alerts last updated more than olderThanDays ago, or
// all finished ones for nil. includeActive deletes everything.
func (m *Manager) Purge(olderThanDays *int, includeActive bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if includeActive {
		m.cancelAll()
	}
	all, err := m.List()
	if err != nil {
		return err
	}
	var ids []string
	for _, a := range all {
		old := olderThanDays == nil || time.Since(time.UnixMilli(a.UpdatedAt)).Hours() > float64(*olderThanDays)*24
		if includeActive || a.Status != "active" && old {
			ids = append(ids, a.ID)
		}
	}
	if err = m.db.DeleteAlerts(ids); err != nil {
		return err
	}
	return m.sync()
}

func (m *Manager) ExportText() (string, error) {
	all, err := m.List()
	if err != nil {
		return "", err
	}
	iso := func(ms int64) string { return time.UnixMilli(ms).UTC().Format("2006-01-02T15:04:05.000Z") }
	lines := []string{"webircchat Alerts", "Exported " + iso(time.Now().UnixMilli())}
	for _, section := range []string{"CURRENT ALERTS", "HISTORY"} {
		lines = append(lines, "", section)
		for _, a := range all {
			if (a.Status == "active") != (section == "CURRENT ALERTS") {
				continue
			}
			context := a.NetworkName
			if context != "" && a.Target != "" {
				context += " / "
			}
			lines = append(lines, "",
				fmt.Sprintf("%s [%s] %s ×%d", iso(a.CreatedAt), a.Status, a.Title, a.Count),
				context+a.Target, a.Message, "Updated "+iso(a.UpdatedAt))
			if a.ResolutionNote != nil && *a.ResolutionNote != "" {
				lines = append(lines, *a.ResolutionNote)
			}
		}
	}
	return strings.Join(lines, "\n") + "\n", nil
}

func (m *Manager) cancelAll() {
	for key := range m.pending {
		m.cancel(key)
	}
}

// Close drops delayed alerts.
func (m *Manager) Close() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.cancelAll()
}
