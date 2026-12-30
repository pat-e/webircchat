package main

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"sync"
	"syscall"
	"time"

	"webircchat/internal/alerts"
	"webircchat/internal/config"
	"webircchat/internal/db"
	"webircchat/internal/dcc"
	"webircchat/internal/debuglog"
	"webircchat/internal/httpapi"
	"webircchat/internal/irc"
	"webircchat/internal/queue"
	"webircchat/internal/yamlstore"
)

func main() {
	if err := run(); err != nil {
		slog.Error("WebIRCChat stopped", "error", err)
		os.Exit(1)
	}
}

func run() error {
	c, err := config.Load()
	if err != nil {
		return err
	}
	root, err := os.Getwd()
	if err != nil {
		return err
	}
	if filepath.Base(root) == "server-go" {
		root = filepath.Dir(filepath.Dir(root))
	}
	d, err := db.Open(c)
	if err != nil {
		return err
	}
	defer func() {
		if err := d.Close(); err != nil {
			slog.Error("Cannot save everything on shutdown", "error", err)
		}
	}()
	files, err := yamlstore.Open(c.ConfigDir, root)
	if err != nil {
		return err
	}
	hub := httpapi.NewHub()
	alertManager := alerts.New(d, hub.Push)
	defer alertManager.Close()
	chat := irc.New(d, alertManager, hub.Push, nil)
	chat.ChatlogDir = c.ChatlogDir
	chat.CustomFilters = files.Filters.Rules
	var api *httpapi.Server
	dbg := debuglog.New(c.DebugLogDir, debuglog.DefaultMaxBytes, func() { api.DebugLimit() })
	dbg.Secrets = d.NickServSecrets
	defer dbg.Close()
	chat.Debug = dbg
	receiver := dcc.New(c.DownloadDir, c.IncompleteDir)
	receiver.Debug = dbg
	hub.OnAllDisconnected = chat.ClearArchiveCache
	defer func() {
		if err := chat.Close(); err != nil {
			slog.Error("Cannot save pending messages", "error", err)
		}
	}()
	downloads, err := queue.New(d, files, chat, alertManager, hub.Push, receiver)
	if err != nil {
		return err
	}
	defer downloads.Close()
	chat.Request = downloads.Request
	hooks := irc.Hooks{Transfers: downloads.Transfers, Tick: downloads.Tick, DCC: downloads.HandleDCC, Notice: downloads.HandleNotice}
	api = httpapi.New(httpapi.Options{Debug: dbg, Config: c, DB: d, Files: files, Hub: hub, Alerts: alertManager, IRC: chat, Queue: downloads})
	defer api.Close()
	if d.Settings().DebugLogEnabled {
		if err := dbg.Resume(); err != nil {
			slog.Error("Cannot resume debug trace", "error", err)
			if _, err = d.UpdateSettings(config.Patch{"debugLogEnabled": []byte("false")}); err != nil {
				return err
			}
		}
	}
	if err := chat.Start(files, hooks); err != nil {
		return err
	}
	srv := &http.Server{Addr: net.JoinHostPort(c.Host, strconv.Itoa(c.Port)), Handler: api, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 90 * time.Second}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	var background sync.WaitGroup
	background.Go(func() {
		every(ctx, time.Minute, 24*time.Hour, func() {
			if err := chat.Sweep(ctx, time.Now()); err != nil && ctx.Err() == nil {
				slog.Error("Cannot clean up old messages", "error", err)
			}
		})
	})
	background.Go(func() { d.Maintain(ctx) })
	background.Go(func() { d.KeepCheckpointed(ctx) })
	background.Go(func() { d.KeepSnapshots(ctx) })
	// Finish all before the deferred calls above close the database.
	defer func() { stop(); background.Wait() }()
	done := make(chan error, 1)
	go func() { done <- srv.ListenAndServe() }()
	slog.Info("WebIRCChat listening", "address", srv.Addr, "basePath", c.BasePath)
	select {
	case err := <-done:
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
		return nil
	case <-ctx.Done():
		stop()
		// Docker kills the container after 10 seconds, and the pack index is saved
		// after this.
		timeout, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		api.Close()
		return srv.Shutdown(timeout)
	}
}

// every runs fn after the first delay and then at each interval until ctx ends.
func every(ctx context.Context, first, interval time.Duration, fn func()) {
	timer := time.NewTimer(first)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			fn()
			timer.Reset(interval)
		}
	}
}
