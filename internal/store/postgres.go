package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/dusan/page-report/internal/store/db"
)

// pgUniqueViolation is the SQLSTATE for a unique constraint violation.
const pgUniqueViolation = "23505"

type postgresStore struct {
	pool *pgxpool.Pool
	q    *db.Queries
}

// Open connects to the Postgres database at url, applies pending migrations,
// and returns a Store.
func Open(ctx context.Context, url string) (Store, error) {
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, fmt.Errorf("parse database_url: %w", err)
	}
	return OpenConfig(ctx, cfg)
}

// OpenConfig is Open for an already-parsed pool config. Tests use it to pin
// the connection's search_path to a private schema.
func OpenConfig(ctx context.Context, cfg *pgxpool.Config) (Store, error) {
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("open postgres: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("connect to postgres: %w", err)
	}
	if err := Migrate(ctx, pool); err != nil {
		pool.Close()
		return nil, err
	}
	return &postgresStore{pool: pool, q: db.New(pool)}, nil
}

// IsDuplicateID reports whether err came from inserting an already-used id.
// The only unique constraint a page insert can hit is its primary key.
func IsDuplicateID(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == pgUniqueViolation
}

// legacyLabels returns the non-empty values of o's email, login and subject.
// Rows predating the owner_subject column carry only a created_by label, so
// those are what they are matched against. Never nil: a nil slice would encode
// as SQL NULL.
func legacyLabels(o Owner) []string {
	labels := []string{}
	for _, v := range []string{o.Email, o.Login, o.Subject} {
		if v != "" {
			labels = append(labels, v)
		}
	}
	return labels
}

func (s *postgresStore) CreatePage(ctx context.Context, p Page) error {
	err := s.q.CreatePage(ctx, db.CreatePageParams{
		ID: p.ID, Title: p.Title, Content: p.Content, ContentType: p.ContentType,
		SizeBytes: p.SizeBytes, CreatedAt: p.CreatedAt, CreatedBy: p.CreatedBy,
		OwnerSubject: p.OwnerSubject, SessionSource: p.SessionSource,
		SessionID: p.SessionID, SessionTitle: p.SessionTitle,
	})
	if err != nil {
		return fmt.Errorf("create page %s: %w", p.ID, err)
	}
	return nil
}

func (s *postgresStore) GetPage(ctx context.Context, id string) (Page, error) {
	row, err := s.q.GetPage(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return Page{}, ErrNotFound
	}
	if err != nil {
		return Page{}, fmt.Errorf("get page: %w", err)
	}
	return pageFromRow(row), nil
}

func (s *postgresStore) GetPageForOwner(ctx context.Context, id string, o Owner) (Page, error) {
	row, err := s.q.GetPageForOwner(ctx, db.GetPageForOwnerParams{
		ID: id, Subject: o.Subject, LegacyLabels: legacyLabels(o),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return Page{}, ErrNotFound
	}
	if err != nil {
		return Page{}, fmt.Errorf("get page: %w", err)
	}
	return pageFromRow(row), nil
}

func (s *postgresStore) ListPagesByOwner(ctx context.Context, o Owner, f PageFilter) ([]Page, error) {
	rows, err := s.q.ListPagesByOwner(ctx, db.ListPagesByOwnerParams{
		Subject:         o.Subject,
		LegacyLabels:    legacyLabels(o),
		FilterBySession: f.SessionSource != "" || f.SessionID != "",
		SessionSource:   f.SessionSource,
		SessionID:       f.SessionID,
	})
	if err != nil {
		return nil, fmt.Errorf("list pages: %w", err)
	}
	var pages []Page
	for _, r := range rows {
		pages = append(pages, Page{
			ID: r.ID, Title: r.Title, ContentType: r.ContentType, SizeBytes: r.SizeBytes,
			CreatedAt: r.CreatedAt.UTC(), CreatedBy: r.CreatedBy, OwnerSubject: r.OwnerSubject,
			SessionSource: r.SessionSource, SessionID: r.SessionID, SessionTitle: r.SessionTitle,
		})
	}
	return pages, nil
}

func (s *postgresStore) DeletePageForOwner(ctx context.Context, id string, o Owner) error {
	n, err := s.q.DeletePageForOwner(ctx, db.DeletePageForOwnerParams{
		ID: id, Subject: o.Subject, LegacyLabels: legacyLabels(o),
	})
	if err != nil {
		return fmt.Errorf("delete page %s: %w", id, err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *postgresStore) PrunePagesForOwner(ctx context.Context, cutoff time.Time, o Owner) (int64, error) {
	n, err := s.q.PrunePagesForOwner(ctx, db.PrunePagesForOwnerParams{
		Cutoff: cutoff, Subject: o.Subject, LegacyLabels: legacyLabels(o),
	})
	if err != nil {
		return 0, fmt.Errorf("prune pages: %w", err)
	}
	return n, nil
}

func pageFromRow(r db.Page) Page {
	return Page{
		ID: r.ID, Title: r.Title, Content: r.Content, ContentType: r.ContentType,
		SizeBytes: r.SizeBytes, CreatedAt: r.CreatedAt.UTC(), CreatedBy: r.CreatedBy,
		OwnerSubject: r.OwnerSubject, SessionSource: r.SessionSource,
		SessionID: r.SessionID, SessionTitle: r.SessionTitle,
	}
}

// --- tokens ---

func (s *postgresStore) CreateToken(ctx context.Context, t Token) error {
	err := s.q.CreateToken(ctx, db.CreateTokenParams{
		ID: t.ID, Name: t.Name, TokenHash: t.Hash, OwnerSubject: t.OwnerSubject,
		OwnerLogin: t.OwnerLogin, OwnerEmail: t.OwnerEmail,
		CreatedAt: t.CreatedAt, ExpiresAt: t.ExpiresAt,
	})
	if err != nil {
		return fmt.Errorf("create token %s: %w", t.ID, err)
	}
	return nil
}

func (s *postgresStore) GetToken(ctx context.Context, id string) (Token, error) {
	row, err := s.q.GetToken(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return Token{}, ErrNotFound
	}
	if err != nil {
		return Token{}, fmt.Errorf("get token %s: %w", id, err)
	}
	return tokenFromRow(row), nil
}

func (s *postgresStore) ListTokensByOwner(ctx context.Context, subject string) ([]Token, error) {
	rows, err := s.q.ListTokensByOwner(ctx, subject)
	if err != nil {
		return nil, fmt.Errorf("list tokens: %w", err)
	}
	var tokens []Token
	for _, r := range rows {
		tokens = append(tokens, tokenFromRow(r))
	}
	return tokens, nil
}

func (s *postgresStore) UpdateTokenHash(ctx context.Context, id, subject, hash string) error {
	n, err := s.q.UpdateTokenHash(ctx, db.UpdateTokenHashParams{
		TokenHash: hash, ID: id, Subject: subject,
	})
	if err != nil {
		return fmt.Errorf("rotate token %s: %w", id, err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *postgresStore) RevokeToken(ctx context.Context, id, subject string) error {
	now := time.Now().UTC()
	n, err := s.q.RevokeToken(ctx, db.RevokeTokenParams{
		RevokedAt: &now, ID: id, Subject: subject,
	})
	if err != nil {
		return fmt.Errorf("revoke token %s: %w", id, err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *postgresStore) DeleteToken(ctx context.Context, id, subject string) error {
	n, err := s.q.DeleteToken(ctx, db.DeleteTokenParams{ID: id, Subject: subject})
	if err != nil {
		return fmt.Errorf("delete token %s: %w", id, err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *postgresStore) TouchToken(ctx context.Context, id string, at time.Time) error {
	if err := s.q.TouchToken(ctx, db.TouchTokenParams{LastUsedAt: &at, ID: id}); err != nil {
		return fmt.Errorf("touch token %s: %w", id, err)
	}
	return nil
}

func tokenFromRow(r db.ApiToken) Token {
	return Token{
		ID: r.ID, Name: r.Name, Hash: r.TokenHash, OwnerSubject: r.OwnerSubject,
		OwnerLogin: r.OwnerLogin, OwnerEmail: r.OwnerEmail, CreatedAt: r.CreatedAt.UTC(),
		LastUsedAt: utcPtr(r.LastUsedAt), ExpiresAt: utcPtr(r.ExpiresAt), RevokedAt: utcPtr(r.RevokedAt),
	}
}

// --- web sessions ---

func (s *postgresStore) CreateSession(ctx context.Context, w WebSession) error {
	err := s.q.CreateSession(ctx, db.CreateSessionParams{
		ID: w.ID, SecretHash: w.SecretHash, Subject: w.Subject, Email: w.Email,
		Login: w.Login, CreatedAt: w.CreatedAt, AuthTime: w.AuthTime,
		LastSeenAt: w.LastSeenAt, ExpiresAt: w.ExpiresAt, UserAgent: w.UserAgent,
	})
	if err != nil {
		return fmt.Errorf("create session %s: %w", w.ID, err)
	}
	return nil
}

func (s *postgresStore) GetSession(ctx context.Context, id string) (WebSession, error) {
	row, err := s.q.GetSession(ctx, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return WebSession{}, ErrNotFound
	}
	if err != nil {
		return WebSession{}, fmt.Errorf("get session: %w", err)
	}
	return sessionFromRow(row), nil
}

func (s *postgresStore) TouchSession(ctx context.Context, id string, at time.Time) error {
	if err := s.q.TouchSession(ctx, db.TouchSessionParams{LastSeenAt: at, ID: id}); err != nil {
		return fmt.Errorf("touch session %s: %w", id, err)
	}
	return nil
}

func (s *postgresStore) ListSessions(ctx context.Context, subject string, now time.Time) ([]WebSession, error) {
	rows, err := s.q.ListActiveSessionsBySubject(ctx, db.ListActiveSessionsBySubjectParams{
		Subject: subject, Now: now,
	})
	if err != nil {
		return nil, fmt.Errorf("list sessions: %w", err)
	}
	return sessionsFromRows(rows), nil
}

func (s *postgresStore) ListAllSessions(ctx context.Context, now time.Time) ([]WebSession, error) {
	rows, err := s.q.ListActiveSessions(ctx, now)
	if err != nil {
		return nil, fmt.Errorf("list all sessions: %w", err)
	}
	return sessionsFromRows(rows), nil
}

func (s *postgresStore) RevokeSession(ctx context.Context, id string) error {
	now := time.Now().UTC()
	n, err := s.q.RevokeSession(ctx, db.RevokeSessionParams{RevokedAt: &now, ID: id})
	if err != nil {
		return fmt.Errorf("revoke session %s: %w", id, err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *postgresStore) RevokeSessionForSubject(ctx context.Context, id, subject string) error {
	now := time.Now().UTC()
	n, err := s.q.RevokeSessionForSubject(ctx, db.RevokeSessionForSubjectParams{
		RevokedAt: &now, ID: id, Subject: subject,
	})
	if err != nil {
		return fmt.Errorf("revoke session %s: %w", id, err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *postgresStore) RevokeSessionsForSubject(ctx context.Context, subject string) (int64, error) {
	now := time.Now().UTC()
	n, err := s.q.RevokeSessionsForSubject(ctx, db.RevokeSessionsForSubjectParams{
		RevokedAt: &now, Subject: subject,
	})
	if err != nil {
		return 0, fmt.Errorf("revoke sessions: %w", err)
	}
	return n, nil
}

func (s *postgresStore) DeleteExpiredSessions(ctx context.Context, before time.Time) (int64, error) {
	n, err := s.q.DeleteExpiredSessions(ctx, before)
	if err != nil {
		return 0, fmt.Errorf("delete expired sessions: %w", err)
	}
	return n, nil
}

func sessionFromRow(r db.WebSession) WebSession {
	return WebSession{
		ID: r.ID, SecretHash: r.SecretHash, Subject: r.Subject, Email: r.Email,
		Login: r.Login, CreatedAt: r.CreatedAt.UTC(), AuthTime: r.AuthTime.UTC(),
		LastSeenAt: r.LastSeenAt.UTC(), ExpiresAt: r.ExpiresAt.UTC(),
		UserAgent: r.UserAgent, RevokedAt: utcPtr(r.RevokedAt),
	}
}

func sessionsFromRows(rows []db.WebSession) []WebSession {
	var out []WebSession
	for _, r := range rows {
		out = append(out, sessionFromRow(r))
	}
	return out
}

func utcPtr(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	u := t.UTC()
	return &u
}

func (s *postgresStore) Ping(ctx context.Context) error {
	return s.q.Ping(ctx)
}

func (s *postgresStore) Close() error {
	s.pool.Close()
	return nil
}
