// Package store keeps the list of connected apps ("grants") in a small
// SQLite file. Keys are stored only as SHA-256 hashes, so the file never
// contains anything that could be used to connect.
package store

import (
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"sync"
	"time"

	_ "modernc.org/sqlite" // pure-Go SQLite driver
)

// KeyPrefix starts every key, so a key is recognisable if it leaks.
const KeyPrefix = "sk-local-"

var (
	// ErrNotFound means no grant matches.
	ErrNotFound = errors.New("no such grant")
	// ErrRevoked means the grant exists but access was removed.
	ErrRevoked = errors.New("grant revoked")
)

// Grant is one app's permission to use the gateway.
type Grant struct {
	ID         string
	AppName    string
	CreatedAt  time.Time
	LastUsedAt *time.Time
	Revoked    bool
}

// Store is a handle on the state file. Several processes may open it.
// sharedMu serialises changes to the pool's shared state (see Update).
type Store struct {
	db       *sql.DB
	sharedMu sync.Mutex
}

const schema = `CREATE TABLE IF NOT EXISTS grants (
	id           TEXT PRIMARY KEY,
	app_name     TEXT NOT NULL,
	key_hash     TEXT NOT NULL UNIQUE,
	created_at   INTEGER NOT NULL,
	last_used_at INTEGER,
	revoked      INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS usage (
	grant_id          TEXT NOT NULL,
	day               TEXT NOT NULL,
	requests          INTEGER NOT NULL DEFAULT 0,
	prompt_tokens     INTEGER NOT NULL DEFAULT 0,
	completion_tokens INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY (grant_id, day)
);
CREATE TABLE IF NOT EXISTS settings (
	key   TEXT PRIMARY KEY,
	value TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS members (
	id          TEXT PRIMARY KEY,
	name        TEXT NOT NULL,
	fingerprint TEXT NOT NULL UNIQUE,
	addr        TEXT NOT NULL DEFAULT '',
	added_at    INTEGER NOT NULL,
	changed_at  INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE IF NOT EXISTS removals (
	id          TEXT PRIMARY KEY,
	fingerprint TEXT NOT NULL,
	removed_at  INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS phones (
	id         TEXT PRIMARY KEY,
	name       TEXT NOT NULL,
	key_hash   TEXT NOT NULL UNIQUE,
	added_by   TEXT NOT NULL,
	added_at   INTEGER NOT NULL,
	changed_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS removed_phones (
	id         TEXT PRIMARY KEY,
	key_hash   TEXT NOT NULL,
	removed_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS pool_settings (
	key        TEXT PRIMARY KEY,
	value      TEXT NOT NULL,
	changed_at INTEGER NOT NULL
)`

// Open opens the state file at path, creating it (readable by the user
// only) and its schema if needed.
func Open(path string) (*Store, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open state file: %w", err)
	}
	f.Close()
	if err := os.Chmod(path, 0o600); err != nil {
		return nil, fmt.Errorf("protect state file: %w", err)
	}
	db, err := sql.Open("sqlite", path+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)")
	if err != nil {
		return nil, fmt.Errorf("open state file: %w", err)
	}
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("prepare state file: %w", err)
	}
	if _, err := db.Exec(activitySchema); err != nil {
		db.Close()
		return nil, fmt.Errorf("prepare state file: %w", err)
	}
	for _, t := range extra {
		if _, err := db.Exec(t.Schema); err != nil {
			db.Close()
			return nil, fmt.Errorf("prepare state file: %w", err)
		}
	}
	if err := addChangedAt(db); err != nil {
		db.Close()
		return nil, fmt.Errorf("prepare state file: %w", err)
	}
	return &Store{db: db}, nil
}

// Close releases the state file.
func (s *Store) Close() error { return s.db.Close() }

func hashKey(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:])
}

// CreateGrant makes a new grant and returns its key. The key is returned
// once and cannot be recovered later.
func (s *Store) CreateGrant(appName string) (string, Grant, error) {
	secret := make([]byte, 32)
	idBytes := make([]byte, 8)
	if _, err := rand.Read(secret); err != nil {
		return "", Grant{}, err
	}
	if _, err := rand.Read(idBytes); err != nil {
		return "", Grant{}, err
	}
	key := KeyPrefix + base64.RawURLEncoding.EncodeToString(secret)
	g := Grant{ID: "g_" + hex.EncodeToString(idBytes), AppName: appName, CreatedAt: time.Now().Truncate(time.Second)}
	_, err := s.db.Exec(`INSERT INTO grants (id, app_name, key_hash, created_at) VALUES (?, ?, ?, ?)`,
		g.ID, g.AppName, hashKey(key), g.CreatedAt.Unix())
	if err != nil {
		return "", Grant{}, fmt.Errorf("save grant: %w", err)
	}
	return key, g, nil
}

const columns = `id, app_name, created_at, last_used_at, revoked`

type scanner interface{ Scan(dest ...any) error }

func scanGrant(row scanner) (Grant, error) {
	var g Grant
	var created int64
	var lastUsed sql.NullInt64
	var revoked int
	if err := row.Scan(&g.ID, &g.AppName, &created, &lastUsed, &revoked); err != nil {
		return Grant{}, err
	}
	g.CreatedAt = time.Unix(created, 0)
	if lastUsed.Valid {
		t := time.Unix(lastUsed.Int64, 0)
		g.LastUsedAt = &t
	}
	g.Revoked = revoked != 0
	return g, nil
}

// Lookup finds the grant for a key. It returns ErrNotFound for an unknown
// key and ErrRevoked (with the grant) for a revoked one.
func (s *Store) Lookup(key string) (Grant, error) {
	if key == "" {
		return Grant{}, ErrNotFound
	}
	g, err := scanGrant(s.db.QueryRow(`SELECT `+columns+` FROM grants WHERE key_hash = ?`, hashKey(key)))
	if errors.Is(err, sql.ErrNoRows) {
		return Grant{}, ErrNotFound
	}
	if err != nil {
		return Grant{}, err
	}
	if g.Revoked {
		return g, ErrRevoked
	}
	return g, nil
}

// Revoke removes a grant's access. It takes effect on the next request.
func (s *Store) Revoke(id string) error {
	res, err := s.db.Exec(`UPDATE grants SET revoked = 1 WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// Touch records that a grant was just used.
func (s *Store) Touch(id string) error {
	_, err := s.db.Exec(`UPDATE grants SET last_used_at = ? WHERE id = ?`, time.Now().Unix(), id)
	return err
}

// List returns every grant, newest first.
func (s *Store) List() ([]Grant, error) {
	rows, err := s.db.Query(`SELECT ` + columns + ` FROM grants ORDER BY created_at DESC, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Grant
	for rows.Next() {
		g, err := scanGrant(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

// Usage is what one grant has used. It holds counts only, never content.
type Usage struct {
	Requests         int64 `json:"requests"`
	PromptTokens     int64 `json:"prompt_tokens"`
	CompletionTokens int64 `json:"completion_tokens"`
}

// AddUsage records one request and its token counts against a grant, for
// the current day (local time).
func (s *Store) AddUsage(grantID string, promptTokens, completionTokens int64) error {
	_, err := s.db.Exec(`INSERT INTO usage (grant_id, day, requests, prompt_tokens, completion_tokens)
		VALUES (?, ?, 1, ?, ?)
		ON CONFLICT (grant_id, day) DO UPDATE SET
			requests = requests + 1,
			prompt_tokens = prompt_tokens + excluded.prompt_tokens,
			completion_tokens = completion_tokens + excluded.completion_tokens`,
		grantID, time.Now().Format(time.DateOnly), promptTokens, completionTokens)
	return err
}

// UsageTotal returns everything a grant has used.
func (s *Store) UsageTotal(grantID string) (Usage, error) {
	var u Usage
	err := s.db.QueryRow(`SELECT COALESCE(SUM(requests),0), COALESCE(SUM(prompt_tokens),0),
		COALESCE(SUM(completion_tokens),0) FROM usage WHERE grant_id = ?`, grantID).
		Scan(&u.Requests, &u.PromptTokens, &u.CompletionTokens)
	return u, err
}

// DayUsage is one day's count for one key: "phone:" + a phone's ID, or
// UsageComputer for every app grant on this computer together. Counts only.
type DayUsage struct {
	Day, Key         string
	Requests         int64
	CompletionTokens int64
}

// UsageComputer is DayUsage's key for this computer's own apps.
const UsageComputer = "computer"

// UsageSince returns the counts for day (YYYY-MM-DD) and every day after,
// by day and then key. Apps are never told apart.
func (s *Store) UsageSince(day string) ([]DayUsage, error) {
	rows, err := s.db.Query(`SELECT day,
			CASE WHEN substr(grant_id, 1, 6) = 'phone:' THEN grant_id ELSE ? END AS k,
			SUM(requests), SUM(completion_tokens)
		FROM usage WHERE day >= ? GROUP BY day, k ORDER BY day, k`, UsageComputer, day)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []DayUsage
	for rows.Next() {
		var u DayUsage
		if err := rows.Scan(&u.Day, &u.Key, &u.Requests, &u.CompletionTokens); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// UsageKeep is how long usage rows are kept: two months and a little, more
// than a 30-day report needs.
const UsageKeep = 62 * 24 * time.Hour

// CarriedDay is the day of the row that carries an app grant's counts from
// before the rows kept: earlier than any real day, so UsageSince never
// reads it.
const CarriedDay = "0000-00-00"

// PruneUsage deletes the usage rows of days before cutoff (local time). A
// phone's go; an app grant's are first added to its carried total
// (CarriedDay), so UsageTotal, what the app's Settings show, stays the
// same.
func (s *Store) PruneUsage(cutoff time.Time) error {
	day := cutoff.Format(time.DateOnly)
	return s.Update(func(tx *Tx) error {
		if _, err := tx.q.ExecContext(bg, `INSERT INTO usage (grant_id, day, requests, prompt_tokens, completion_tokens)
			SELECT grant_id, ?, SUM(requests), SUM(prompt_tokens), SUM(completion_tokens)
			FROM usage WHERE day < ? AND day != ? AND substr(grant_id, 1, 6) != 'phone:'
			GROUP BY grant_id
			ON CONFLICT (grant_id, day) DO UPDATE SET
				requests = requests + excluded.requests,
				prompt_tokens = prompt_tokens + excluded.prompt_tokens,
				completion_tokens = completion_tokens + excluded.completion_tokens`,
			CarriedDay, day, CarriedDay); err != nil {
			return err
		}
		_, err := tx.q.ExecContext(bg, `DELETE FROM usage WHERE day < ? AND day != ?`, day, CarriedDay)
		return err
	})
}

// RevokeOthers revokes every live grant named appName except keepID, and
// returns how many it revoked. An app that connects again replaces its
// earlier connection rather than piling up keys.
func (s *Store) RevokeOthers(appName, keepID string) (int, error) {
	res, err := s.db.Exec(`UPDATE grants SET revoked = 1 WHERE app_name = ? AND id != ? AND revoked = 0`, appName, keepID)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}

// CountLive returns how many live grants are named appName.
func (s *Store) CountLive(appName string) (int, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM grants WHERE app_name = ? AND revoked = 0`, appName).Scan(&n)
	return n, err
}

// Setting returns a stored setting, or "" if it was never set.
func (s *Store) Setting(key string) (string, error) { return s.read().Setting(key) }

// SetSetting stores a local setting. Local settings are not pool state, so
// this does not wait for Update.
func (s *Store) SetSetting(key, value string) error { return s.read().SetSetting(key, value) }

// GrantDay is one day's use by one grant.
type GrantDay struct {
	Day string `json:"day"` // YYYY-MM-DD
	Usage
}

// UsageByDay returns a grant's use for each of the last days days, oldest
// first, with days it wasn't used as zeros.
func (s *Store) UsageByDay(grantID string, days int, now time.Time) ([]GrantDay, error) {
	first := now.AddDate(0, 0, -(days - 1)).Format(time.DateOnly)
	rows, err := s.db.Query(`SELECT day, requests, prompt_tokens, completion_tokens FROM usage
		WHERE grant_id = ? AND day >= ?`, grantID, first)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	got := map[string]Usage{}
	for rows.Next() {
		var d string
		var u Usage
		if err := rows.Scan(&d, &u.Requests, &u.PromptTokens, &u.CompletionTokens); err != nil {
			return nil, err
		}
		got[d] = u
	}
	out := make([]GrantDay, 0, days)
	for i := days - 1; i >= 0; i-- {
		d := now.AddDate(0, 0, -i).Format(time.DateOnly)
		out = append(out, GrantDay{Day: d, Usage: got[d]})
	}
	return out, rows.Err()
}
