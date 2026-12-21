package server

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"embed"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"strings"
	"time"

	"github.com/pressly/goose/v3"
	_ "modernc.org/sqlite"

	"github.com/banjo/histori/internal/protocol"
)

//go:embed migrations/*.sql
var migrations embed.FS

// Store is the server's SQLite database: users, passkeys, device tokens
// and the sealed record log. Every query that touches user data is scoped
// by a user (account) id. Ported from banjo/nota internal/server/store.go.
type Store struct {
	db  *sql.DB
	now func() time.Time
}

// Errors returned by Store methods.
var (
	ErrExists   = errors.New("already exists")
	ErrNotFound = errors.New("not found")
)

// OpenStore opens (creating if needed) the database at path and runs the
// embedded goose migrations.
func OpenStore(ctx context.Context, path string) (*Store, error) {
	// WAL lets readers run next to the writer, also across processes (the
	// admin commands open the same file); _txlock=immediate takes the
	// write lock at BEGIN so concurrent writers wait instead of failing.
	dsn := "file:" + path + "?_pragma=busy_timeout(10000)&_pragma=journal_mode(WAL)" +
		"&_pragma=foreign_keys(1)&_pragma=synchronous(NORMAL)&_txlock=immediate"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("server: open database: %w", err)
	}
	db.SetMaxOpenConns(4)
	sub, err := fs.Sub(migrations, "migrations")
	if err != nil {
		db.Close()
		return nil, err
	}
	p, err := goose.NewProvider(goose.DialectSQLite3, db, sub)
	if err != nil {
		db.Close()
		return nil, fmt.Errorf("server: migrations: %w", err)
	}
	if _, err := p.Up(ctx); err != nil {
		db.Close()
		return nil, fmt.Errorf("server: migrate %s: %w", path, err)
	}
	return &Store{db: db, now: time.Now}, nil
}

// Close closes the database.
func (s *Store) Close() error { return s.db.Close() }

// DB is the underlying database (admin tools and tests).
func (s *Store) DB() *sql.DB { return s.db }

func ms(t time.Time) int64 { return t.UnixMilli() }

func fromMS(v int64) time.Time { return time.UnixMilli(v).UTC() }

// User is an account.
type User struct {
	ID        int64     `json:"id"`
	Email     string    `json:"email"`
	CreatedAt time.Time `json:"created_at"`
}

// NormalizeEmail trims and lower-cases an email address and checks that
// it looks like one.
func NormalizeEmail(email string) (string, error) {
	e := strings.ToLower(strings.TrimSpace(email))
	at := strings.LastIndexByte(e, '@')
	if at < 1 || at == len(e)-1 || strings.ContainsAny(e, " \t\r\n") {
		return "", fmt.Errorf("server: %q is not an email address", email)
	}
	return e, nil
}

// AddUser creates a user. It fails with ErrExists for a known email.
func (s *Store) AddUser(ctx context.Context, email string) (User, error) {
	e, err := NormalizeEmail(email)
	if err != nil {
		return User{}, err
	}
	u := User{Email: e, CreatedAt: fromMS(ms(s.now()))}
	err = s.db.QueryRowContext(ctx, `INSERT INTO users (email, created_at) VALUES (?, ?)
		ON CONFLICT (email) DO NOTHING RETURNING id`, e, ms(u.CreatedAt)).Scan(&u.ID)
	if errors.Is(err, sql.ErrNoRows) {
		return User{}, fmt.Errorf("user %s: %w", e, ErrExists)
	}
	return u, err
}

// UserByEmail finds a user.
func (s *Store) UserByEmail(ctx context.Context, email string) (User, error) {
	e, err := NormalizeEmail(email)
	if err != nil {
		return User{}, err
	}
	u := User{Email: e}
	var created int64
	err = s.db.QueryRowContext(ctx, `SELECT id, created_at FROM users WHERE email = ?`, e).Scan(&u.ID, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return User{}, fmt.Errorf("user %s: %w", e, ErrNotFound)
	}
	u.CreatedAt = fromMS(created)
	return u, err
}

// Users lists every user by email.
func (s *Store) Users(ctx context.Context) ([]User, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, email, created_at FROM users ORDER BY email`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []User
	for rows.Next() {
		var u User
		var created int64
		if err := rows.Scan(&u.ID, &u.Email, &created); err != nil {
			return nil, err
		}
		u.CreatedAt = fromMS(created)
		out = append(out, u)
	}
	return out, rows.Err()
}

// Token is a device token's metadata. The secret itself is only known
// when it is created; the database keeps its SHA-256.
type Token struct {
	ID          int64      `json:"id"`
	UserID      int64      `json:"user_id"`
	Email       string     `json:"email"`
	Device      string     `json:"device"`
	Description string     `json:"description"`
	CreatedAt   time.Time  `json:"created_at"`
	LastUsedAt  *time.Time `json:"last_used_at"`
	RevokedAt   *time.Time `json:"revoked_at"`
}

// TokenPrefix starts every device token, so they are easy to spot in
// config files and secret scanners.
const TokenPrefix = "histori_"

func hashToken(t string) string {
	sum := sha256.Sum256([]byte(t))
	return hex.EncodeToString(sum[:])
}

// CreateToken makes a new device token for a user and returns the
// secret, which is not stored and cannot be shown again.
func (s *Store) CreateToken(ctx context.Context, userID int64, device string) (string, Token, error) {
	device = strings.TrimSpace(device)
	if device == "" {
		return "", Token{}, errors.New("server: a token needs a device name")
	}
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", Token{}, err
	}
	secret := TokenPrefix + base64.RawURLEncoding.EncodeToString(b[:])
	t := Token{UserID: userID, Device: device, CreatedAt: fromMS(ms(s.now()))}
	err := s.db.QueryRowContext(ctx, `INSERT INTO tokens (user_id, token_hash, device, created_at)
		VALUES (?, ?, ?, ?) RETURNING id`, userID, hashToken(secret), device, ms(t.CreatedAt)).Scan(&t.ID)
	if err != nil {
		return "", Token{}, err
	}
	return secret, t, nil
}

// Tokens lists the tokens of one user, or of everyone when userID is 0.
func (s *Store) Tokens(ctx context.Context, userID int64) ([]Token, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT t.id, t.user_id, u.email, t.device, t.description, t.created_at,
		t.last_used_at, t.revoked_at FROM tokens t JOIN users u ON u.id = t.user_id
		WHERE ? = 0 OR t.user_id = ? ORDER BY t.id`, userID, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Token
	for rows.Next() {
		var t Token
		var created int64
		var used, revoked sql.NullInt64
		if err := rows.Scan(&t.ID, &t.UserID, &t.Email, &t.Device, &t.Description, &created, &used, &revoked); err != nil {
			return nil, err
		}
		t.CreatedAt = fromMS(created)
		if used.Valid {
			x := fromMS(used.Int64)
			t.LastUsedAt = &x
		}
		if revoked.Valid {
			x := fromMS(revoked.Int64)
			t.RevokedAt = &x
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// RevokeToken revokes a token by id. Revoking twice is not an error.
func (s *Store) RevokeToken(ctx context.Context, id int64) error {
	res, err := s.db.ExecContext(ctx, `UPDATE tokens SET revoked_at = coalesce(revoked_at, ?) WHERE id = ?`, ms(s.now()), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("token %d: %w", id, ErrNotFound)
	}
	return nil
}

// Authenticate looks up a device token. Unknown and revoked tokens fail
// with ErrNotFound.
func (s *Store) Authenticate(ctx context.Context, secret string) (Principal, error) {
	var p Principal
	var used sql.NullInt64
	err := s.db.QueryRowContext(ctx, `SELECT t.id, t.user_id, u.email, t.device, t.last_used_at
		FROM tokens t JOIN users u ON u.id = t.user_id
		WHERE t.token_hash = ? AND t.revoked_at IS NULL`, hashToken(secret)).
		Scan(&p.TokenID, &p.UserID, &p.Email, &p.Device, &used)
	if errors.Is(err, sql.ErrNoRows) {
		return Principal{}, ErrNotFound
	}
	if err != nil {
		return Principal{}, err
	}
	// last_used_at is informational; write it at most once a minute.
	now := ms(s.now())
	if !used.Valid || now-used.Int64 > 60_000 {
		_, _ = s.db.ExecContext(ctx, `UPDATE tokens SET last_used_at = ? WHERE id = ?`, now, p.TokenID)
	}
	return p, nil
}

// querier is a *sql.DB or *sql.Tx.
type querier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

// apiErr builds a protocol error with an HTTP status.
type apiErr struct {
	status int
	body   protocol.Error
}

func (e *apiErr) Error() string { return e.body.Error() }

func badRequest(format string, args ...any) error {
	return &apiErr{http.StatusBadRequest, protocol.Error{Code: protocol.CodeBadRequest, Message: fmt.Sprintf(format, args...)}}
}
