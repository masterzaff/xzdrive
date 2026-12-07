// Command xzdrive runs the xzdrive API server.
//
// Configuration is by environment variable:
//
//	XZD_ADDR               listen address (default ":8080")
//	XZD_DATA_DIR           database and upload staging (default "./data")
//	XZD_KEY_DIR            server.key and kek.key (default "$XZD_DATA_DIR/keys"), e.g.
//	                       "~/secrets/xzdrive"; keep it out of plain copies of the data
//	                       folder (xzdrive's own backups encrypt server.key)
//	XZD_STAGING_DIR        partial uploads (default "$XZD_DATA_DIR/staging")
//	XZD_PUBLIC_URL         external API base URL, e.g. "https://api.example.com"
//	XZD_ALLOWED_ORIGINS    comma-separated web app origins
//	XZD_COOKIE_SECURE      "false" to allow plain-HTTP cookies (local dev only)
//	XZD_SETUP_TOKEN        first-run setup token (random and logged if unset)
//	XZD_TRUSTED_IP_HEADER  client IP header from a trusted proxy, e.g. "CF-Connecting-IP"
//	XZD_CHUNK_MAX          max upload chunk in bytes (default 32 MiB)
//	XZD_CACHE_DIR          cached file contents from remote drives (default "$XZD_DATA_DIR/cache")
//	XZD_CACHE_SIZE         content cache limit, e.g. "20GiB" or "500MiB"; "0" turns it off (default 10GiB)
//	XZD_BACKUP_DIR         backups kept on the server (default "$XZD_DATA_DIR/backups")
//
// To restore a backup, stop the server and run
//
//	xzdrive restore [-force] [-kit FILE] BACKUP
//
// with the same XZD_DATA_DIR and XZD_KEY_DIR.
package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
	_ "time/tzdata" // daily backup times in any time zone, even without the OS's zone files

	"xzdrive/internal/api"
	"xzdrive/internal/backend"
	"xzdrive/internal/keys"
	"xzdrive/internal/store"
	"xzdrive/internal/vfs"
	"xzdrive/internal/xzcrypt"
)

var version = "dev"

// trashRetention is how long deleted items stay restorable.
const trashRetention = 30 * 24 * time.Hour

// searchReindex is how often each mount is re-walked to pick up changes
// made directly on the provider.
const searchReindex = 6 * time.Hour

func main() {
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	if len(os.Args) > 1 && os.Args[1] == "version" {
		fmt.Println(version)
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "health" {
		if err := health(); err != nil {
			fmt.Fprintln(os.Stderr, "xzdrive health:", err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "restore" {
		if err := restore(os.Args[2:]); err != nil {
			fmt.Fprintln(os.Stderr, "xzdrive restore:", err)
			os.Exit(1)
		}
		return
	}
	if err := run(log); err != nil {
		log.Error("fatal", "err", err)
		os.Exit(1)
	}
}

func env(key, def string) string {
	if v, ok := os.LookupEnv(key); ok && v != "" {
		return v
	}
	return def
}

func run(log *slog.Logger) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	dataDir := env("XZD_DATA_DIR", "./data")
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return err
	}
	cfg := api.Config{
		PublicURL:       env("XZD_PUBLIC_URL", "http://localhost:8080"),
		CookieSecure:    env("XZD_COOKIE_SECURE", "true") != "false",
		StagingDir:      env("XZD_STAGING_DIR", filepath.Join(dataDir, "staging")),
		ThumbDir:        filepath.Join(dataDir, "thumbs"),
		SetupToken:      os.Getenv("XZD_SETUP_TOKEN"),
		TrustedIPHeader: os.Getenv("XZD_TRUSTED_IP_HEADER"),
		Argon:           xzcrypt.DefaultArgon2,
		Version:         version,
		BackupDir:       env("XZD_BACKUP_DIR", filepath.Join(dataDir, "backups")),
		Logger:          log,
	}
	for _, o := range strings.Split(os.Getenv("XZD_ALLOWED_ORIGINS"), ",") {
		if o = strings.TrimRight(strings.TrimSpace(o), "/"); o != "" {
			cfg.AllowedOrigins = append(cfg.AllowedOrigins, o)
		}
	}
	if v := os.Getenv("XZD_CHUNK_MAX"); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n <= 0 {
			return fmt.Errorf("XZD_CHUNK_MAX: invalid value %q", v)
		}
		cfg.ChunkMax = n
	}

	st, err := store.Open(filepath.Join(dataDir, "xzdrive.sqlite"))
	if err != nil {
		return err
	}
	defer st.Close()
	km, err := keys.New(ctx, st, env("XZD_KEY_DIR", filepath.Join(dataDir, "keys")), xzcrypt.DefaultArgon2)
	if err != nil {
		return err
	}
	v := vfs.New(st, km)
	cacheSize, err := parseSize(env("XZD_CACHE_SIZE", "10GiB"))
	if err != nil {
		return fmt.Errorf("XZD_CACHE_SIZE: %w", err)
	}
	var cc *backend.ContentCache
	if cacheSize > 0 {
		if cc, err = backend.NewContentCache(env("XZD_CACHE_DIR", filepath.Join(dataDir, "cache")), cacheSize); err != nil {
			return err
		}
	}
	v.EnableCache(cc)
	v.KeepListings(filepath.Join(dataDir, "listings"))
	defer func() {
		if err := v.Close(); err != nil {
			log.Warn("saving cached listings", "err", err)
		}
	}()
	if err := v.LoadMounts(ctx); err != nil {
		return err
	}
	for _, m := range v.Mounts() {
		if m.Err != nil {
			log.Warn("mount unavailable", "mount", m.Name, "err", m.Err)
		}
	}

	if _, err := st.GetMeta(ctx, "login.hash"); errors.Is(err, store.ErrNotFound) && cfg.SetupToken == "" {
		raw := make([]byte, 16)
		rand.Read(raw)
		cfg.SetupToken = hex.EncodeToString(raw)
		log.Info("not set up yet; use this setup token in the web app", "setupToken", cfg.SetupToken)
	}

	srv, err := api.New(ctx, cfg, st, km, v)
	if err != nil {
		return err
	}
	go v.RunIndexer(ctx, searchReindex, func(mount string, err error) {
		log.Warn("indexing mount for search", "mount", mount, "err", err)
	})
	go func() {
		t := time.NewTicker(time.Hour)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if err := st.PruneSessions(ctx); err != nil {
					log.Warn("pruning sessions", "err", err)
				}
				if n, err := v.EmptyTrash(ctx, time.Now().Add(-trashRetention)); err != nil {
					log.Warn("emptying old trash", "purged", n, "err", err)
				} else if n > 0 {
					log.Info("emptied old trash", "purged", n)
				}
			}
		}
	}()

	hs := &http.Server{
		Addr:              env("XZD_ADDR", ":8080"),
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       2 * time.Minute,
		// No read/write timeouts: downloads stream and uploads are long-lived.
	}
	errc := make(chan error, 1)
	go func() { errc <- hs.ListenAndServe() }()
	log.Info("listening", "addr", hs.Addr, "publicURL", cfg.PublicURL, "origins", cfg.AllowedOrigins, "version", version)

	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	log.Info("shutting down")
	sctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	return hs.Shutdown(sctx)
}

// parseSize reads a byte count with an optional binary unit: "10GiB",
// "500MiB", "1T" or plain bytes.
func parseSize(s string) (int64, error) {
	s = strings.TrimSpace(s)
	num := strings.TrimRightFunc(s, func(r rune) bool { return r < '0' || r > '9' })
	unit := strings.ToUpper(strings.TrimSpace(s[len(num):]))
	shift := map[string]uint{"": 0, "B": 0, "K": 10, "KIB": 10, "M": 20, "MIB": 20, "G": 30, "GIB": 30, "T": 40, "TIB": 40}
	sh, ok := shift[unit]
	n, err := strconv.ParseInt(num, 10, 64)
	if !ok || err != nil || n < 0 || n > (1<<62)>>sh {
		return 0, fmt.Errorf("invalid size %q", s)
	}
	return n << sh, nil
}

// health checks that the server in this container answers, for Docker's
// HEALTHCHECK (the image has no shell or curl).
func health() error {
	addr := env("XZD_ADDR", ":8080")
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return err
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	c := http.Client{Timeout: 5 * time.Second}
	resp, err := c.Get("http://" + net.JoinHostPort(host, port) + "/v1/status")
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("status %d", resp.StatusCode)
	}
	return nil
}
