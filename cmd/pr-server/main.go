// Command pr-server runs the page-report HTTP service: one origin serving the
// React dashboard, the ConnectRPC APIs, OAuth login, and the sandboxed report
// pages at /p/{id}.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/dusan/page-report/internal/auth"
	"github.com/dusan/page-report/internal/config"
	"github.com/dusan/page-report/internal/server"
	"github.com/dusan/page-report/internal/store"
	"github.com/dusan/page-report/internal/store/sqliteimport"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Build metadata, injected via -ldflags "-X main.version=..." by the release
// workflow (and by the Dockerfile's VERSION/COMMIT/DATE build args). Without
// ldflags these keep their dev defaults.
var (
	version = "dev"
	commit  = ""
	date    = ""
)

// tokenStore adapts store.Store to the narrow interface the token validator
// needs. The adapter lives here so internal/auth stays free of a dependency on
// the persistence layer.
type tokenStore struct {
	st store.Store
}

func (t tokenStore) GetToken(ctx context.Context, id string) (auth.TokenRecord, error) {
	rec, err := t.st.GetToken(ctx, id)
	if err != nil {
		return auth.TokenRecord{}, err
	}
	return auth.TokenRecord{
		ID:           rec.ID,
		Name:         rec.Name,
		Hash:         rec.Hash,
		OwnerSubject: rec.OwnerSubject,
		OwnerLogin:   rec.OwnerLogin,
		OwnerEmail:   rec.OwnerEmail,
		LastUsedAt:   rec.LastUsedAt,
		ExpiresAt:    rec.ExpiresAt,
		RevokedAt:    rec.RevokedAt,
	}, nil
}

func (t tokenStore) TouchToken(ctx context.Context, id string, at time.Time) error {
	return t.st.TouchToken(ctx, id, at)
}

// sessionStore adapts store.Store to auth.SessionStore, for the same reason as
// tokenStore.
type sessionStore struct {
	st store.Store
}

func (s sessionStore) CreateSession(ctx context.Context, r auth.SessionRecord) error {
	return s.st.CreateSession(ctx, store.WebSession{
		ID: r.ID, SecretHash: r.SecretHash, Subject: r.Subject, Email: r.Email,
		Login: r.Login, CreatedAt: r.CreatedAt, AuthTime: r.AuthTime,
		LastSeenAt: r.LastSeenAt, ExpiresAt: r.ExpiresAt, UserAgent: r.UserAgent,
	})
}

func (s sessionStore) GetSession(ctx context.Context, id string) (auth.SessionRecord, error) {
	w, err := s.st.GetSession(ctx, id)
	if err != nil {
		return auth.SessionRecord{}, err
	}
	return auth.SessionRecord{
		ID: w.ID, SecretHash: w.SecretHash, Subject: w.Subject, Email: w.Email,
		Login: w.Login, CreatedAt: w.CreatedAt, AuthTime: w.AuthTime,
		LastSeenAt: w.LastSeenAt, ExpiresAt: w.ExpiresAt, UserAgent: w.UserAgent,
		RevokedAt: w.RevokedAt,
	}, nil
}

func (s sessionStore) TouchSession(ctx context.Context, id string, at time.Time) error {
	return s.st.TouchSession(ctx, id, at)
}

func (s sessionStore) RevokeSession(ctx context.Context, id string) error {
	return s.st.RevokeSession(ctx, id)
}

// sessionRetention is how long an expired session row is kept before cleanup,
// so a recently expired login can still be looked at.
const sessionRetention = 7 * 24 * time.Hour

// cleanupSessions deletes long-expired session rows every hour until ctx ends.
func cleanupSessions(ctx context.Context, st store.Store) {
	t := time.NewTicker(time.Hour)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			n, err := st.DeleteExpiredSessions(ctx, time.Now().Add(-sessionRetention))
			if err != nil {
				if ctx.Err() == nil {
					log.Printf("session cleanup: %v", err)
				}
				continue
			}
			if n > 0 {
				log.Printf("session cleanup: deleted %d expired sessions", n)
			}
		}
	}
}

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	if len(os.Args) > 1 && os.Args[1] == "import-sqlite" {
		return runImportSQLite(os.Args[2:])
	}

	configPath := flag.String("config", "", "path to YAML config file (default: ./config.yml if present)")
	showVersion := flag.Bool("version", false, "print build metadata and exit")
	flag.Parse()

	// Answered before touching config or the database so that `-version` works
	// on a container that is otherwise unconfigured.
	if *showVersion {
		fmt.Printf("pr-server %s (%s, %s)\n", version, commit, date)
		return nil
	}

	cfg, err := config.Load(*configPath)
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	st, err := store.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer st.Close()

	// CLI credentials are minted by this server, so bearer validation is a
	// local lookup: there is no call out to the identity provider on the
	// request path. The provider is only involved in human web login.
	validator := auth.NewStoreValidator(tokenStore{st: st})

	sessions := auth.NewSessionManager(cfg, sessionStore{st: st})
	if err := auth.SetupGoth(cfg); err != nil {
		return err
	}
	allow := auth.NewAllowlist(cfg.Allowlist)

	go cleanupSessions(ctx, st)

	srv := server.New(cfg, st, validator, allow, sessions, auth.Handlers(sessions, allow))

	httpServer := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		log.Printf("pr-server %s listening on %s (base url: %s)",
			version, cfg.ListenAddr, cfg.BaseURL)
		errCh <- httpServer.ListenAndServe()
	}()

	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
		log.Print("shutting down")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := httpServer.Shutdown(shutdownCtx); err != nil && !errors.Is(err, http.ErrServerClosed) {
			return err
		}
		return nil
	}
}

// runImportSQLite copies a legacy SQLite database into the configured Postgres
// database. It is a one-off step for installs that predate the Postgres move.
func runImportSQLite(args []string) error {
	fs := flag.NewFlagSet("import-sqlite", flag.ContinueOnError)
	configPath := fs.String("config", "", "path to YAML config file (default: ./config.yml if present)")
	from := fs.String("from", "", "path to the old SQLite database file (required)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *from == "" {
		return errors.New("import-sqlite: --from <path> is required")
	}

	cfg, err := config.Load(*configPath)
	if err != nil {
		return err
	}
	pgCfg, err := pgxpool.ParseConfig(cfg.DatabaseURL)
	if err != nil {
		return fmt.Errorf("parse database_url: %w", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	_, err = sqliteimport.Run(ctx, pgCfg, *from, os.Stdout)
	return err
}
