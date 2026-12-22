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
	"syscall"
	"time"

	"webircchat/internal/config"
	"webircchat/internal/db"
	"webircchat/internal/httpapi"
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
	defer d.Close()
	files, err := yamlstore.Open(c.ConfigDir, root)
	if err != nil {
		return err
	}
	api := httpapi.New(c, d, files)
	defer api.Close()
	srv := &http.Server{Addr: net.JoinHostPort(c.Host, strconv.Itoa(c.Port)), Handler: api, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 90 * time.Second}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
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
		timeout, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		api.Close()
		return srv.Shutdown(timeout)
	}
}
