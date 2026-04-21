package users

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/alexedwards/argon2id"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type AliasMode string

const (
	AliasNone AliasMode = "none"
	AliasPlus AliasMode = "plus"
	AliasFull AliasMode = "full"
)

func ParseAliasMode(s string) (AliasMode, error) {
	switch AliasMode(strings.ToLower(strings.TrimSpace(s))) {
	case AliasNone:
		return AliasNone, nil
	case AliasPlus:
		return AliasPlus, nil
	case AliasFull:
		return AliasFull, nil
	}
	return "", fmt.Errorf("invalid alias_mode %q", s)
}

type User struct {
	ID         uuid.UUID
	Username   string
	AliasMode  AliasMode
	AliasValue string
	Enabled    bool
	CreatedAt  time.Time
	UpdatedAt  time.Time
	LastUsedAt *time.Time
}

var (
	ErrNotFound     = errors.New("user not found")
	ErrDisabled     = errors.New("user disabled")
	ErrBadPassword  = errors.New("invalid password")
	ErrUsernameTake = errors.New("username already taken")
)

type Store struct {
	pool   *pgxpool.Pool
	params *argon2id.Params
}

func NewStore(pool *pgxpool.Pool) *Store {
	return &Store{pool: pool, params: argon2id.DefaultParams}
}

// Hash exposes argon2id.CreateHash for tests / admin flows.
func (s *Store) Hash(password string) (string, error) {
	return argon2id.CreateHash(password, s.params)
}

// Create inserts a new user, returning the row.
func (s *Store) Create(ctx context.Context, username, password string, mode AliasMode, aliasValue string, enabled bool) (*User, error) {
	if err := validateUsername(username); err != nil {
		return nil, err
	}
	if err := ValidateAlias(mode, aliasValue); err != nil {
		return nil, err
	}
	hash, err := s.Hash(password)
	if err != nil {
		return nil, fmt.Errorf("hash: %w", err)
	}
	row := s.pool.QueryRow(ctx,
		`INSERT INTO gateway_users (username, password_hash, alias_mode, alias_value, enabled)
		 VALUES ($1,$2,$3,$4,$5)
		 RETURNING id, username, alias_mode, COALESCE(alias_value,''), enabled, created_at, updated_at, last_used_at`,
		username, hash, string(mode), nullIfEmpty(aliasValue), enabled)
	u := &User{}
	if err := scan(row, u); err != nil {
		if isUniqueViolation(err) {
			return nil, ErrUsernameTake
		}
		return nil, err
	}
	return u, nil
}

// Get returns a user by ID.
func (s *Store) Get(ctx context.Context, id uuid.UUID) (*User, error) {
	row := s.pool.QueryRow(ctx,
		`SELECT id, username, alias_mode, COALESCE(alias_value,''), enabled, created_at, updated_at, last_used_at
		 FROM gateway_users WHERE id = $1`, id)
	u := &User{}
	if err := scan(row, u); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return u, nil
}

// GetByUsername loads a user by SMTP username.
func (s *Store) GetByUsername(ctx context.Context, username string) (*User, error) {
	row := s.pool.QueryRow(ctx,
		`SELECT id, username, alias_mode, COALESCE(alias_value,''), enabled, created_at, updated_at, last_used_at
		 FROM gateway_users WHERE username = $1`, username)
	u := &User{}
	if err := scan(row, u); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return u, nil
}

// List returns users ordered by username.
func (s *Store) List(ctx context.Context) ([]User, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT id, username, alias_mode, COALESCE(alias_value,''), enabled, created_at, updated_at, last_used_at
		 FROM gateway_users ORDER BY username`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []User
	for rows.Next() {
		u := User{}
		if err := rows.Scan(&u.ID, &u.Username, (*string)(&u.AliasMode), &u.AliasValue,
			&u.Enabled, &u.CreatedAt, &u.UpdatedAt, &u.LastUsedAt); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// Update modifies alias settings and enabled flag.
func (s *Store) Update(ctx context.Context, id uuid.UUID, mode AliasMode, aliasValue string, enabled bool) (*User, error) {
	if err := ValidateAlias(mode, aliasValue); err != nil {
		return nil, err
	}
	row := s.pool.QueryRow(ctx,
		`UPDATE gateway_users SET alias_mode=$2, alias_value=$3, enabled=$4, updated_at=now()
		 WHERE id=$1
		 RETURNING id, username, alias_mode, COALESCE(alias_value,''), enabled, created_at, updated_at, last_used_at`,
		id, string(mode), nullIfEmpty(aliasValue), enabled)
	u := &User{}
	if err := scan(row, u); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return u, nil
}

// Delete removes a user.
func (s *Store) Delete(ctx context.Context, id uuid.UUID) error {
	ct, err := s.pool.Exec(ctx, `DELETE FROM gateway_users WHERE id = $1`, id)
	if err != nil {
		return err
	}
	if ct.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// ResetPassword updates the password hash and returns the new hash.
func (s *Store) ResetPassword(ctx context.Context, id uuid.UUID, password string) error {
	hash, err := s.Hash(password)
	if err != nil {
		return fmt.Errorf("hash: %w", err)
	}
	ct, err := s.pool.Exec(ctx,
		`UPDATE gateway_users SET password_hash=$2, updated_at=now() WHERE id=$1`, id, hash)
	if err != nil {
		return err
	}
	if ct.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// Authenticate verifies the SMTP AUTH credentials and returns the user if valid.
func (s *Store) Authenticate(ctx context.Context, username, password string) (*User, error) {
	row := s.pool.QueryRow(ctx,
		`SELECT id, username, password_hash, alias_mode, COALESCE(alias_value,''), enabled, created_at, updated_at, last_used_at
		 FROM gateway_users WHERE username = $1`, username)
	u := &User{}
	var hash string
	err := row.Scan(&u.ID, &u.Username, &hash, (*string)(&u.AliasMode), &u.AliasValue,
		&u.Enabled, &u.CreatedAt, &u.UpdatedAt, &u.LastUsedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	if !u.Enabled {
		return nil, ErrDisabled
	}
	ok, err := argon2id.ComparePasswordAndHash(password, hash)
	if err != nil {
		return nil, fmt.Errorf("compare: %w", err)
	}
	if !ok {
		return nil, ErrBadPassword
	}
	return u, nil
}

// MarkUsed bumps last_used_at to now. Errors are returned to caller.
func (s *Store) MarkUsed(ctx context.Context, id uuid.UUID) error {
	_, err := s.pool.Exec(ctx, `UPDATE gateway_users SET last_used_at = now() WHERE id = $1`, id)
	return err
}

// ValidateAlias checks that alias_value is consistent with alias_mode.
func ValidateAlias(mode AliasMode, value string) error {
	v := strings.TrimSpace(value)
	switch mode {
	case AliasNone:
		if v != "" {
			return errors.New("alias_value must be empty when alias_mode=none")
		}
	case AliasPlus:
		if v == "" {
			return errors.New("alias_value (label) is required when alias_mode=plus")
		}
		if strings.ContainsAny(v, "@ \t\r\n") {
			return errors.New("alias_value must be a simple label (no @ or whitespace)")
		}
	case AliasFull:
		if v == "" || !strings.Contains(v, "@") {
			return errors.New("alias_value must be a full email address when alias_mode=full")
		}
	default:
		return fmt.Errorf("invalid alias_mode %q", mode)
	}
	return nil
}

func validateUsername(u string) error {
	u = strings.TrimSpace(u)
	if u == "" {
		return errors.New("username is required")
	}
	if len(u) > 128 {
		return errors.New("username too long")
	}
	for _, r := range u {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case r == '.' || r == '-' || r == '_' || r == '@' || r == '+':
		default:
			return fmt.Errorf("invalid character %q in username", r)
		}
	}
	return nil
}

func nullIfEmpty(s string) any {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	return s
}

func scan(row pgx.Row, u *User) error {
	return row.Scan(&u.ID, &u.Username, (*string)(&u.AliasMode), &u.AliasValue,
		&u.Enabled, &u.CreatedAt, &u.UpdatedAt, &u.LastUsedAt)
}

func isUniqueViolation(err error) bool {
	return err != nil && strings.Contains(err.Error(), "SQLSTATE 23505")
}
