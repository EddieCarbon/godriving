package store

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/jakubtomiczek/godriving/internal/domain"
)

//go:embed migrations.sql
var migrationsSQL string

var (
	ErrNotFound      = errors.New("not found")
	ErrAlreadyExists = errors.New("already exists")
)

type PostgresStore struct {
	pool *pgxpool.Pool
}

func NewPostgres(ctx context.Context, databaseURL string) (*PostgresStore, error) {
	cfg, err := pgxpool.ParseConfig(databaseURL)
	if err != nil {
		return nil, fmt.Errorf("parse database url: %w", err)
	}
	cfg.MaxConns = 30
	cfg.MinConns = 2
	cfg.MaxConnLifetime = 30 * time.Minute

	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("connect postgres: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("ping postgres: %w", err)
	}
	s := &PostgresStore{pool: pool}
	if err := s.Migrate(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("migrate postgres: %w", err)
	}
	return s, nil
}

func (s *PostgresStore) Close() {
	s.pool.Close()
}

func (s *PostgresStore) Migrate(ctx context.Context) error {
	_, err := s.pool.Exec(ctx, migrationsSQL)
	return err
}

func (s *PostgresStore) CreateUser(ctx context.Context, email, passwordHash string) (*domain.User, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	var u domain.User
	err := s.pool.QueryRow(ctx, `
		INSERT INTO users (email, password_hash)
		VALUES ($1, $2)
		RETURNING id, email, password_hash, ntfy_topic, telegram_chat_id, created_at
	`, email, passwordHash).Scan(&u.ID, &u.Email, &u.PasswordHash, &u.NtfyTopic, &u.TelegramChatID, &u.CreatedAt)
	if err != nil {
		if pgErr, ok := errors.AsType[*pgconn.PgError](err); ok && pgErr.Code == "23505" {
			return nil, ErrAlreadyExists
		}
		return nil, err
	}
	return &u, nil
}

func (s *PostgresStore) GetUserByEmail(ctx context.Context, email string) (*domain.User, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	var u domain.User
	err := s.pool.QueryRow(ctx, `
		SELECT id, email, password_hash, ntfy_topic, telegram_chat_id, created_at
		FROM users WHERE email = $1
	`, email).Scan(&u.ID, &u.Email, &u.PasswordHash, &u.NtfyTopic, &u.TelegramChatID, &u.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &u, err
}

func (s *PostgresStore) GetUserByID(ctx context.Context, id int64) (*domain.User, error) {
	var u domain.User
	err := s.pool.QueryRow(ctx, `
		SELECT id, email, password_hash, ntfy_topic, telegram_chat_id, created_at
		FROM users WHERE id = $1
	`, id).Scan(&u.ID, &u.Email, &u.PasswordHash, &u.NtfyTopic, &u.TelegramChatID, &u.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &u, err
}

func (s *PostgresStore) UpdateUserNotificationSettings(ctx context.Context, userID int64, ntfyTopic, telegramChatID string) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE users SET ntfy_topic = $2, telegram_chat_id = $3 WHERE id = $1
	`, userID, strings.TrimSpace(ntfyTopic), strings.TrimSpace(telegramChatID))
	return err
}

func (s *PostgresStore) CreateSession(ctx context.Context, tokenHash string, userID int64, expiresAt time.Time) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO user_sessions (token_hash, user_id, expires_at)
		VALUES ($1, $2, $3)
	`, tokenHash, userID, expiresAt)
	return err
}

func (s *PostgresStore) GetUserBySessionHash(ctx context.Context, tokenHash string) (*domain.User, error) {
	var u domain.User
	err := s.pool.QueryRow(ctx, `
		SELECT u.id, u.email, u.password_hash, u.ntfy_topic, u.telegram_chat_id, u.created_at
		FROM user_sessions s
		JOIN users u ON u.id = s.user_id
		WHERE s.token_hash = $1 AND s.expires_at > NOW()
	`, tokenHash).Scan(&u.ID, &u.Email, &u.PasswordHash, &u.NtfyTopic, &u.TelegramChatID, &u.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &u, err
}

func (s *PostgresStore) DeleteSession(ctx context.Context, tokenHash string) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM user_sessions WHERE token_hash = $1`, tokenHash)
	return err
}

func (s *PostgresStore) CreateExtensionToken(ctx context.Context, userID int64, name, tokenHash string) (*domain.ExtensionToken, error) {
	var t domain.ExtensionToken
	err := s.pool.QueryRow(ctx, `
		INSERT INTO extension_tokens (user_id, name, token_hash)
		VALUES ($1, $2, $3)
		RETURNING id, user_id, name, token_hash, last_seen_at, created_at
	`, userID, strings.TrimSpace(name), tokenHash).Scan(
		&t.ID, &t.UserID, &t.Name, &t.TokenHash, &t.LastSeenAt, &t.CreatedAt,
	)
	return &t, err
}

func (s *PostgresStore) ListExtensionTokens(ctx context.Context, userID int64) ([]domain.ExtensionToken, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, user_id, name, token_hash, last_seen_at, created_at
		FROM extension_tokens
		WHERE user_id = $1
		ORDER BY created_at DESC
	`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []domain.ExtensionToken
	for rows.Next() {
		var t domain.ExtensionToken
		if err := rows.Scan(&t.ID, &t.UserID, &t.Name, &t.TokenHash, &t.LastSeenAt, &t.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *PostgresStore) DeleteExtensionToken(ctx context.Context, userID, tokenID int64) error {
	_, err := s.pool.Exec(ctx, `
		DELETE FROM extension_tokens WHERE id = $1 AND user_id = $2
	`, tokenID, userID)
	return err
}

func (s *PostgresStore) AuthenticateExtensionToken(ctx context.Context, tokenHash string) (*domain.ExtensionToken, error) {
	var t domain.ExtensionToken
	err := s.pool.QueryRow(ctx, `
		UPDATE extension_tokens
		SET last_seen_at = NOW()
		WHERE token_hash = $1
		RETURNING id, user_id, name, token_hash, last_seen_at, created_at
	`, tokenHash).Scan(&t.ID, &t.UserID, &t.Name, &t.TokenHash, &t.LastSeenAt, &t.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &t, err
}

func (s *PostgresStore) CreateWatchRule(ctx context.Context, r *domain.WatchRule) (*domain.WatchRule, error) {
	examTypes := make([]string, len(r.ExamTypes))
	for i, et := range r.ExamTypes {
		examTypes[i] = string(et)
	}
	orgIDs := make([]int32, len(r.OrganizationIDs))
	for i, id := range r.OrganizationIDs {
		orgIDs[i] = int32(id)
	}

	var out domain.WatchRule
	var rawOrgs []int32
	var rawTypes []string
	var mode string
	err := s.pool.QueryRow(ctx, `
		INSERT INTO watch_rules (
			user_id, organization_ids, category, exam_types,
			start_date, end_date, earliest_hour, latest_hour, booking_mode, active
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, TRUE)
		RETURNING id, user_id, organization_ids, category, exam_types,
		          start_date, end_date, earliest_hour, latest_hour, booking_mode, active, created_at, updated_at
	`, r.UserID, orgIDs, r.Category, examTypes, r.StartDate, r.EndDate,
		r.EarliestHour, r.LatestHour, string(r.BookingMode)).Scan(
		&out.ID, &out.UserID, &rawOrgs, &out.Category, &rawTypes,
		&out.StartDate, &out.EndDate, &out.EarliestHour, &out.LatestHour,
		&mode, &out.Active, &out.CreatedAt, &out.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	out.OrganizationIDs = int32ToInt(rawOrgs)
	out.ExamTypes = strToExamTypes(rawTypes)
	out.BookingMode = domain.BookingMode(mode)
	return &out, nil
}

func (s *PostgresStore) ListUserWatchRules(ctx context.Context, userID int64) ([]domain.WatchRule, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, user_id, organization_ids, category, exam_types,
		       start_date, end_date, earliest_hour, latest_hour, booking_mode, active, created_at, updated_at
		FROM watch_rules
		WHERE user_id = $1
		ORDER BY created_at DESC
	`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanWatchRules(rows)
}

// ListActiveWatchRulesByCategory returns rules ordered FIFO by created_at so the
// Fair Dispatch Queue gives priority to users waiting the longest.
func (s *PostgresStore) ListActiveWatchRulesByCategory(ctx context.Context, category string) ([]domain.WatchRule, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, user_id, organization_ids, category, exam_types,
		       start_date, end_date, earliest_hour, latest_hour, booking_mode, active, created_at, updated_at
		FROM watch_rules
		WHERE active = TRUE AND category = $1
		ORDER BY created_at ASC, id ASC
	`, category)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanWatchRules(rows)
}

// ListActiveScanTargets deduplicates thousands of user WatchRules into the
// minimal set of (organization_id, category) pairs, prioritized by watcher count.
func (s *PostgresStore) ListActiveScanTargets(ctx context.Context) ([]domain.ScanTarget, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT org_id, category, COUNT(DISTINCT user_id) AS watcher_count
		FROM watch_rules, UNNEST(organization_ids) AS org_id
		WHERE active = TRUE
		GROUP BY org_id, category
		ORDER BY watcher_count DESC, org_id ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var targets []domain.ScanTarget
	for rows.Next() {
		var t domain.ScanTarget
		if err := rows.Scan(&t.OrganizationID, &t.Category, &t.WatcherCount); err != nil {
			return nil, err
		}
		targets = append(targets, t)
	}
	return targets, rows.Err()
}

func (s *PostgresStore) CountActiveWatchRules(ctx context.Context) (int, error) {
	var n int
	err := s.pool.QueryRow(ctx, `SELECT COUNT(*) FROM watch_rules WHERE active = TRUE`).Scan(&n)
	return n, err
}

func (s *PostgresStore) ToggleWatchRule(ctx context.Context, userID, ruleID int64, active bool) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE watch_rules SET active = $3, updated_at = NOW()
		WHERE id = $1 AND user_id = $2
	`, ruleID, userID, active)
	return err
}

func (s *PostgresStore) DeleteWatchRule(ctx context.Context, userID, ruleID int64) error {
	_, err := s.pool.Exec(ctx, `
		DELETE FROM watch_rules WHERE id = $1 AND user_id = $2
	`, ruleID, userID)
	return err
}

func (s *PostgresStore) CreateBookingClaim(ctx context.Context, c *domain.BookingClaim) (*domain.BookingClaim, error) {
	var out domain.BookingClaim
	var et, mode, status string
	err := s.pool.QueryRow(ctx, `
		INSERT INTO booking_claims (
			slot_key, user_id, watch_rule_id, organization_id, word_name,
			category, exam_type, slot_datetime, booking_mode, status, detail
		)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11)
		RETURNING id, slot_key, user_id, watch_rule_id, organization_id, word_name,
		          category, exam_type, slot_datetime, booking_mode, status, reservation_id, detail, created_at, updated_at
	`, c.SlotKey, c.UserID, c.WatchRuleID, c.OrganizationID, c.WordName,
		c.Category, string(c.ExamType), c.SlotDateTime, string(c.BookingMode),
		string(c.Status), c.Detail).Scan(
		&out.ID, &out.SlotKey, &out.UserID, &out.WatchRuleID, &out.OrganizationID, &out.WordName,
		&out.Category, &et, &out.SlotDateTime, &mode, &status, &out.ReservationID, &out.Detail,
		&out.CreatedAt, &out.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	out.ExamType = domain.ExamType(et)
	out.BookingMode = domain.BookingMode(mode)
	out.Status = domain.ClaimStatus(status)
	return &out, nil
}

func (s *PostgresStore) UpdateBookingClaim(ctx context.Context, claimID int64, status domain.ClaimStatus, reservationID, detail string) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE booking_claims
		SET status = $2,
		    reservation_id = CASE WHEN $3 <> '' THEN $3 ELSE reservation_id END,
		    detail = $4,
		    updated_at = NOW()
		WHERE id = $1
	`, claimID, string(status), reservationID, detail)
	return err
}

func (s *PostgresStore) ListUserBookingClaims(ctx context.Context, userID int64, limit int) ([]domain.BookingClaim, error) {
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	rows, err := s.pool.Query(ctx, `
		SELECT id, slot_key, user_id, watch_rule_id, organization_id, word_name,
		       category, exam_type, slot_datetime, booking_mode, status, reservation_id, detail, created_at, updated_at
		FROM booking_claims
		WHERE user_id = $1
		ORDER BY created_at DESC
		LIMIT $2
	`, userID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []domain.BookingClaim
	for rows.Next() {
		var c domain.BookingClaim
		var et, mode, status string
		if err := rows.Scan(
			&c.ID, &c.SlotKey, &c.UserID, &c.WatchRuleID, &c.OrganizationID, &c.WordName,
			&c.Category, &et, &c.SlotDateTime, &mode, &status, &c.ReservationID, &c.Detail,
			&c.CreatedAt, &c.UpdatedAt,
		); err != nil {
			return nil, err
		}
		c.ExamType = domain.ExamType(et)
		c.BookingMode = domain.BookingMode(mode)
		c.Status = domain.ClaimStatus(status)
		out = append(out, c)
	}
	return out, rows.Err()
}

func scanWatchRules(rows pgx.Rows) ([]domain.WatchRule, error) {
	var out []domain.WatchRule
	for rows.Next() {
		var r domain.WatchRule
		var rawOrgs []int32
		var rawTypes []string
		var mode string
		if err := rows.Scan(
			&r.ID, &r.UserID, &rawOrgs, &r.Category, &rawTypes,
			&r.StartDate, &r.EndDate, &r.EarliestHour, &r.LatestHour,
			&mode, &r.Active, &r.CreatedAt, &r.UpdatedAt,
		); err != nil {
			return nil, err
		}
		r.OrganizationIDs = int32ToInt(rawOrgs)
		r.ExamTypes = strToExamTypes(rawTypes)
		r.BookingMode = domain.BookingMode(mode)
		out = append(out, r)
	}
	return out, rows.Err()
}

func int32ToInt(in []int32) []int {
	out := make([]int, len(in))
	for i, v := range in {
		out[i] = int(v)
	}
	return out
}

func strToExamTypes(in []string) []domain.ExamType {
	out := make([]domain.ExamType, len(in))
	for i, v := range in {
		out[i] = domain.ExamType(v)
	}
	return out
}
