package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"github.com/dusan/page-report/internal/store/db"
)

type sqliteStore struct {
	db *sql.DB
	q  *db.Queries
}

// Open opens (creating if needed) the SQLite database at path, applies
// pending migrations, and returns a Store.
func Open(ctx context.Context, path string) (Store, error) {
	dsn := fmt.Sprintf("file:%s?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(ON)", path)
	sdb, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open sqlite %s: %w", path, err)
	}
	// A single connection sidesteps SQLITE_BUSY between concurrent writers.
	sdb.SetMaxOpenConns(1)

	if err := Migrate(ctx, sdb); err != nil {
		sdb.Close()
		return nil, err
	}
	return &sqliteStore{db: sdb, q: db.New(sdb)}, nil
}

// IsDuplicateID reports whether err came from inserting an already-used id.
func IsDuplicateID(err error) bool {
	return err != nil && strings.Contains(err.Error(), "UNIQUE constraint failed: pages.id")
}

// legacyLabels returns the non-empty values of o's email, login and subject.
// Rows predating the owner_subject column carry only a created_by label, so
// those are what they are matched against. An empty result expands to
// `IN (NULL)`, which matches nothing: an owner with only a subject matches
// legacy rows by nothing.
func legacyLabels(o Owner) []string {
	labels := []string{}
	for _, v := range []string{o.Email, o.Login, o.Subject} {
		if v != "" {
			labels = append(labels, v)
		}
	}
	return labels
}

// Timestamps are stored as unix seconds (INTEGER); NULL means unset.

func unix(t time.Time) int64 { return t.Unix() }

func fromUnix(n int64) time.Time { return time.Unix(n, 0).UTC() }

func nullUnix(t *time.Time) sql.NullInt64 {
	if t == nil {
		return sql.NullInt64{}
	}
	return sql.NullInt64{Int64: t.Unix(), Valid: true}
}

func timePtr(n sql.NullInt64) *time.Time {
	if !n.Valid {
		return nil
	}
	t := fromUnix(n.Int64)
	return &t
}

func (s *sqliteStore) CreatePage(ctx context.Context, p Page) error {
	err := s.q.CreatePage(ctx, db.CreatePageParams{
		ID: p.ID, Title: p.Title, Content: p.Content, ContentType: p.ContentType,
		SizeBytes: p.SizeBytes, CreatedAt: unix(p.CreatedAt), CreatedBy: p.CreatedBy,
		OwnerSubject: p.OwnerSubject, SessionSource: p.SessionSource,
		SessionID: p.SessionID, SessionTitle: p.SessionTitle,
	})
	if err != nil {
		return fmt.Errorf("create page %s: %w", p.ID, err)
	}
	return nil
}

func (s *sqliteStore) GetPage(ctx context.Context, id string) (Page, error) {
	row, err := s.q.GetPage(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return Page{}, ErrNotFound
	}
	if err != nil {
		return Page{}, fmt.Errorf("get page: %w", err)
	}
	return pageFromRow(row), nil
}

func (s *sqliteStore) GetPageForOwner(ctx context.Context, id string, o Owner) (Page, error) {
	row, err := s.q.GetPageForOwner(ctx, db.GetPageForOwnerParams{
		ID: id, Subject: o.Subject, LegacyLabels: legacyLabels(o),
	})
	if errors.Is(err, sql.ErrNoRows) {
		return Page{}, ErrNotFound
	}
	if err != nil {
		return Page{}, fmt.Errorf("get page: %w", err)
	}
	return pageFromRow(row), nil
}

func (s *sqliteStore) ListPagesByOwner(ctx context.Context, o Owner, f PageFilter) ([]Page, error) {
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
			CreatedAt: fromUnix(r.CreatedAt), CreatedBy: r.CreatedBy, OwnerSubject: r.OwnerSubject,
			SessionSource: r.SessionSource, SessionID: r.SessionID, SessionTitle: r.SessionTitle,
		})
	}
	return pages, nil
}

func (s *sqliteStore) DeletePageForOwner(ctx context.Context, id string, o Owner) error {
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

func (s *sqliteStore) PrunePagesForOwner(ctx context.Context, cutoff time.Time, o Owner) (int64, error) {
	n, err := s.q.PrunePagesForOwner(ctx, db.PrunePagesForOwnerParams{
		Cutoff: unix(cutoff), Subject: o.Subject, LegacyLabels: legacyLabels(o),
	})
	if err != nil {
		return 0, fmt.Errorf("prune pages: %w", err)
	}
	return n, nil
}

func pageFromRow(r db.Page) Page {
	return Page{
		ID: r.ID, Title: r.Title, Content: r.Content, ContentType: r.ContentType,
		SizeBytes: r.SizeBytes, CreatedAt: fromUnix(r.CreatedAt), CreatedBy: r.CreatedBy,
		OwnerSubject: r.OwnerSubject, SessionSource: r.SessionSource,
		SessionID: r.SessionID, SessionTitle: r.SessionTitle,
	}
}

// --- tokens ---

func (s *sqliteStore) CreateToken(ctx context.Context, t Token) error {
	err := s.q.CreateToken(ctx, db.CreateTokenParams{
		ID: t.ID, Name: t.Name, TokenHash: t.Hash, OwnerSubject: t.OwnerSubject,
		OwnerLogin: t.OwnerLogin, OwnerEmail: t.OwnerEmail,
		CreatedAt: unix(t.CreatedAt), ExpiresAt: nullUnix(t.ExpiresAt),
	})
	if err != nil {
		return fmt.Errorf("create token %s: %w", t.ID, err)
	}
	return nil
}

func (s *sqliteStore) GetToken(ctx context.Context, id string) (Token, error) {
	row, err := s.q.GetToken(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return Token{}, ErrNotFound
	}
	if err != nil {
		return Token{}, fmt.Errorf("get token %s: %w", id, err)
	}
	return tokenFromRow(row), nil
}

func (s *sqliteStore) ListTokensByOwner(ctx context.Context, subject string) ([]Token, error) {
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

func (s *sqliteStore) UpdateTokenHash(ctx context.Context, id, subject, hash string) error {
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

func (s *sqliteStore) RevokeToken(ctx context.Context, id, subject string) error {
	now := time.Now().UTC()
	n, err := s.q.RevokeToken(ctx, db.RevokeTokenParams{
		RevokedAt: sql.NullInt64{Int64: now.Unix(), Valid: true}, ID: id, Subject: subject,
	})
	if err != nil {
		return fmt.Errorf("revoke token %s: %w", id, err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *sqliteStore) DeleteToken(ctx context.Context, id, subject string) error {
	n, err := s.q.DeleteToken(ctx, db.DeleteTokenParams{ID: id, Subject: subject})
	if err != nil {
		return fmt.Errorf("delete token %s: %w", id, err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *sqliteStore) TouchToken(ctx context.Context, id string, at time.Time) error {
	if err := s.q.TouchToken(ctx, db.TouchTokenParams{LastUsedAt: sql.NullInt64{Int64: at.Unix(), Valid: true}, ID: id}); err != nil {
		return fmt.Errorf("touch token %s: %w", id, err)
	}
	return nil
}

func tokenFromRow(r db.ApiToken) Token {
	return Token{
		ID: r.ID, Name: r.Name, Hash: r.TokenHash, OwnerSubject: r.OwnerSubject,
		OwnerLogin: r.OwnerLogin, OwnerEmail: r.OwnerEmail, CreatedAt: fromUnix(r.CreatedAt),
		LastUsedAt: timePtr(r.LastUsedAt), ExpiresAt: timePtr(r.ExpiresAt), RevokedAt: timePtr(r.RevokedAt),
	}
}

// --- web sessions ---

func (s *sqliteStore) CreateSession(ctx context.Context, w WebSession) error {
	err := s.q.CreateSession(ctx, db.CreateSessionParams{
		ID: w.ID, SecretHash: w.SecretHash, Subject: w.Subject, Email: w.Email,
		Login: w.Login, CreatedAt: unix(w.CreatedAt), AuthTime: unix(w.AuthTime),
		LastSeenAt: unix(w.LastSeenAt), ExpiresAt: unix(w.ExpiresAt), UserAgent: w.UserAgent,
	})
	if err != nil {
		return fmt.Errorf("create session %s: %w", w.ID, err)
	}
	return nil
}

func (s *sqliteStore) GetSession(ctx context.Context, id string) (WebSession, error) {
	row, err := s.q.GetSession(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return WebSession{}, ErrNotFound
	}
	if err != nil {
		return WebSession{}, fmt.Errorf("get session: %w", err)
	}
	return sessionFromRow(row), nil
}

func (s *sqliteStore) TouchSession(ctx context.Context, id string, at time.Time) error {
	if err := s.q.TouchSession(ctx, db.TouchSessionParams{LastSeenAt: unix(at), ID: id}); err != nil {
		return fmt.Errorf("touch session %s: %w", id, err)
	}
	return nil
}

func (s *sqliteStore) ListSessions(ctx context.Context, subject string, now time.Time) ([]WebSession, error) {
	rows, err := s.q.ListActiveSessionsBySubject(ctx, db.ListActiveSessionsBySubjectParams{
		Subject: subject, Now: unix(now),
	})
	if err != nil {
		return nil, fmt.Errorf("list sessions: %w", err)
	}
	return sessionsFromRows(rows), nil
}

func (s *sqliteStore) ListAllSessions(ctx context.Context, now time.Time) ([]WebSession, error) {
	rows, err := s.q.ListActiveSessions(ctx, unix(now))
	if err != nil {
		return nil, fmt.Errorf("list all sessions: %w", err)
	}
	return sessionsFromRows(rows), nil
}

func (s *sqliteStore) RevokeSession(ctx context.Context, id string) error {
	now := time.Now().UTC()
	n, err := s.q.RevokeSession(ctx, db.RevokeSessionParams{RevokedAt: sql.NullInt64{Int64: now.Unix(), Valid: true}, ID: id})
	if err != nil {
		return fmt.Errorf("revoke session %s: %w", id, err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *sqliteStore) RevokeSessionForSubject(ctx context.Context, id, subject string) error {
	now := time.Now().UTC()
	n, err := s.q.RevokeSessionForSubject(ctx, db.RevokeSessionForSubjectParams{
		RevokedAt: sql.NullInt64{Int64: now.Unix(), Valid: true}, ID: id, Subject: subject,
	})
	if err != nil {
		return fmt.Errorf("revoke session %s: %w", id, err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *sqliteStore) RevokeSessionsForSubject(ctx context.Context, subject string) (int64, error) {
	now := time.Now().UTC()
	n, err := s.q.RevokeSessionsForSubject(ctx, db.RevokeSessionsForSubjectParams{
		RevokedAt: sql.NullInt64{Int64: now.Unix(), Valid: true}, Subject: subject,
	})
	if err != nil {
		return 0, fmt.Errorf("revoke sessions: %w", err)
	}
	return n, nil
}

func (s *sqliteStore) DeleteExpiredSessions(ctx context.Context, before time.Time) (int64, error) {
	n, err := s.q.DeleteExpiredSessions(ctx, unix(before))
	if err != nil {
		return 0, fmt.Errorf("delete expired sessions: %w", err)
	}
	return n, nil
}

func sessionFromRow(r db.WebSession) WebSession {
	return WebSession{
		ID: r.ID, SecretHash: r.SecretHash, Subject: r.Subject, Email: r.Email,
		Login: r.Login, CreatedAt: fromUnix(r.CreatedAt), AuthTime: fromUnix(r.AuthTime),
		LastSeenAt: fromUnix(r.LastSeenAt), ExpiresAt: fromUnix(r.ExpiresAt),
		UserAgent: r.UserAgent, RevokedAt: timePtr(r.RevokedAt),
	}
}

func sessionsFromRows(rows []db.WebSession) []WebSession {
	var out []WebSession
	for _, r := range rows {
		out = append(out, sessionFromRow(r))
	}
	return out
}

func (s *sqliteStore) Ping(ctx context.Context) error {
	return s.db.PingContext(ctx)
}

func (s *sqliteStore) Close() error {
	return s.db.Close()
}
