// azathoth-api: pintu login Azathoth Online.
//
//	HP pemain   --kode Google Play Games-->  POST /v1/login           --> session_id + PlayerId
//	HP pemain   --session_id-->              POST /v1/tickets         --> tiket sekali pakai
//	Game server --tiket + kunci-->           POST /v1/tickets/redeem  --> PlayerId + daftar karakter
//	HP pemain   --token Akun Unity-->        POST /v1/links           --> akun yang sama di Android dan iPhone
package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"azathoth-api/internal/googleplay"
	"azathoth-api/internal/httpapi"
	"azathoth-api/internal/store"
	"azathoth-api/internal/unityauth"
)

func main() {
	log := slog.New(slog.NewTextHandler(os.Stdout, nil))
	if err := run(log); err != nil {
		log.Error("API berhenti", "error", err)
		os.Exit(1)
	}
}

type config struct {
	addr, databaseURL, serverKey, projectID, environmentID string
	googleClientFile, unityAccountsClientID                string // kosong = penyedia itu belum dipakai
	allowMemory                                            bool
	ticketTTL, sessionTTL                                  time.Duration
}

func loadConfig(getenv func(string) string) (config, error) {
	c := config{
		addr:          getenv("AZ_ADDR"),
		databaseURL:   getenv("AZ_DATABASE_URL"),
		serverKey:     getenv("AZ_SERVER_KEY"),
		projectID:     getenv("AZ_UNITY_PROJECT_ID"),
		environmentID: getenv("AZ_UNITY_ENVIRONMENT_ID"),
		allowMemory:   getenv("AZ_ALLOW_MEMORY_STORE") == "true",
		ticketTTL:     time.Minute,
		sessionTTL:    30 * 24 * time.Hour,

		googleClientFile:      getenv("AZ_GOOGLE_CLIENT_FILE"),
		unityAccountsClientID: getenv("AZ_UNITY_ACCOUNTS_CLIENT_ID"),
	}
	if c.addr == "" {
		c.addr = "127.0.0.1:8080"
	}
	if raw := getenv("AZ_TICKET_TTL"); raw != "" {
		ttl, err := time.ParseDuration(raw)
		if err != nil || ttl < 10*time.Second || ttl > 10*time.Minute {
			return c, errors.New("AZ_TICKET_TTL harus antara 10s dan 10m")
		}
		c.ticketTTL = ttl
	}
	if raw := getenv("AZ_SESSION_TTL"); raw != "" {
		ttl, err := time.ParseDuration(raw)
		if err != nil || ttl < time.Hour || ttl > 365*24*time.Hour {
			return c, errors.New("AZ_SESSION_TTL harus antara 1h dan 8760h")
		}
		c.sessionTTL = ttl
	}
	// Lebih baik menolak menyala daripada menyala tanpa pengaman.
	switch {
	case len(c.serverKey) < 32:
		return c, errors.New("AZ_SERVER_KEY wajib diisi, minimal 32 karakter")
	case c.projectID == "" || c.environmentID == "":
		return c, errors.New("AZ_UNITY_PROJECT_ID dan AZ_UNITY_ENVIRONMENT_ID wajib diisi")
	case c.databaseURL == "" && !c.allowMemory:
		return c, errors.New("AZ_DATABASE_URL kosong. Untuk mencoba tanpa database, isi AZ_ALLOW_MEMORY_STORE=true")
	}
	return c, nil
}

func run(log *slog.Logger) error {
	if err := loadDotEnv(".env"); err != nil {
		return err
	}
	cfg, err := loadConfig(os.Getenv)
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	var db store.Store
	if cfg.databaseURL != "" {
		openCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		if db, err = store.OpenPostgres(openCtx, cfg.databaseURL); err != nil {
			return fmt.Errorf("PostgreSQL: %w", err)
		}
		log.Info("memakai PostgreSQL")
	} else {
		db = store.NewMemory()
		log.Warn("memakai penyimpanan sementara: semua data hilang saat API dimatikan")
	}
	defer db.Close()

	api := &httpapi.API{
		Tokens:     unityauth.New(cfg.projectID, cfg.environmentID),
		Store:      db,
		ServerKey:  cfg.serverKey,
		TicketTTL:  cfg.ticketTTL,
		SessionTTL: cfg.sessionTTL,
		Log:        log,
	}
	if cfg.googleClientFile != "" {
		google, err := googleplay.Load(cfg.googleClientFile)
		if err != nil {
			return fmt.Errorf("AZ_GOOGLE_CLIENT_FILE: %w", err)
		}
		api.Google = google
	} else {
		log.Warn("AZ_GOOGLE_CLIENT_FILE kosong: login Google Play Games mati")
	}
	if cfg.unityAccountsClientID != "" {
		api.UnityAccounts = unityauth.NewAccounts(cfg.unityAccountsClientID)
	} else {
		log.Warn("AZ_UNITY_ACCOUNTS_CLIENT_ID kosong: menautkan Akun Unity mati")
	}
	server := &http.Server{
		Addr:              cfg.addr,
		Handler:           api.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      15 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}

	failed := make(chan error, 1)
	go func() { failed <- server.ListenAndServe() }()
	log.Info("API siap", "alamat", "http://"+cfg.addr)

	select {
	case err := <-failed:
		return err
	case <-ctx.Done():
		// Permintaan yang sedang berjalan diselesaikan dulu.
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		log.Info("API dimatikan")
		return server.Shutdown(shutdownCtx)
	}
}

// loadDotEnv membaca KEY=VALUE. Variabel yang sudah ada di environment tidak ditimpa.
func loadDotEnv(path string) error {
	file, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer file.Close()

	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		line := strings.TrimSpace(strings.TrimPrefix(scanner.Text(), "\ufeff"))
		key, value, ok := strings.Cut(line, "=")
		if !ok || strings.HasPrefix(line, "#") {
			continue
		}
		key = strings.TrimSpace(key)
		if _, exists := os.LookupEnv(key); !exists {
			os.Setenv(key, strings.Trim(strings.TrimSpace(value), `"`))
		}
	}
	return scanner.Err()
}
