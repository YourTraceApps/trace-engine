package store

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"strings"
	"time"
)

// ErrNoMember means no computer in the pool matches.
var ErrNoMember = errors.New("no such computer")

// Member is one paired computer in the pool. Addr is its last known host:port.
// ChangedAt is when the entry last changed anywhere in the pool; the pool's
// last-change-wins merge compares it. It is kept to the millisecond.
type Member struct {
	ID          string
	Name        string
	Fingerprint string
	Addr        string
	AddedAt     time.Time
	ChangedAt   time.Time
}

// Removal records that a computer was taken out of the pool, so the removal
// spreads to the other members and a stale list cannot bring it back.
type Removal struct {
	ID, Fingerprint string
	RemovedAt       time.Time
}

// Millis is the stored and sent form of a pool time: Unix milliseconds, with
// 0 for the zero time.
func Millis(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixMilli()
}

// FromMillis turns Millis back into a time, in UTC.
func FromMillis(ms int64) time.Time {
	if ms == 0 {
		return time.Time{}
	}
	return time.UnixMilli(ms).UTC()
}

const memberColumns = `id, name, fingerprint, addr, added_at, changed_at`

func scanMember(row scanner) (Member, error) {
	var m Member
	var added, changed int64
	if err := row.Scan(&m.ID, &m.Name, &m.Fingerprint, &m.Addr, &added, &changed); err != nil {
		return Member{}, err
	}
	m.AddedAt = time.Unix(added, 0)
	m.ChangedAt = FromMillis(changed)
	return m, nil
}

// addChangedAt adds members.changed_at to a state file made before it
// existed. Those rows get 0, so any dated change or removal beats them.
func addChangedAt(db *sql.DB) error {
	rows, err := db.Query(`SELECT name FROM pragma_table_info('members')`)
	if err != nil {
		return err
	}
	found := false
	for rows.Next() {
		var col string
		if err := rows.Scan(&col); err != nil {
			rows.Close()
			return err
		}
		found = found || col == "changed_at"
	}
	rows.Close()
	if err := rows.Err(); err != nil || found {
		return err
	}
	_, err = db.Exec(`ALTER TABLE members ADD COLUMN changed_at INTEGER NOT NULL DEFAULT 0`)
	return err
}

// querier is what Tx runs statements on: the database, or one connection
// inside a transaction.
type querier interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// Tx reads and changes members, removals and pool settings. Inside Update
// it is one transaction; use only its methods there, never the Store's.
type Tx struct{ q querier }

var bg = context.Background()

// Update runs fn as one transaction over the pool's shared state. Updates
// run one at a time in this process (and BEGIN IMMEDIATE keeps other
// processes' writes out), so a decision fn makes from what it read still
// holds when it writes. Every write to members, removals and pool settings
// goes through Update. fn's error rolls everything back. If fn panics, the
// transaction is rolled back before the panic goes on, and a connection
// that cannot be rolled back is thrown away rather than reused while still
// inside the transaction.
func (s *Store) Update(fn func(*Tx) error) error {
	s.sharedMu.Lock()
	defer s.sharedMu.Unlock()
	c, err := s.db.Conn(bg)
	if err != nil {
		return err
	}
	committed := false
	defer func() {
		if !committed {
			if _, err := c.ExecContext(bg, `ROLLBACK`); err != nil {
				// ErrBadConn makes database/sql close the connection
				// instead of returning it to the pool.
				_ = c.Raw(func(any) error { return driver.ErrBadConn })
			}
		}
		c.Close()
	}()
	if _, err := c.ExecContext(bg, `BEGIN IMMEDIATE`); err != nil {
		committed = true // nothing to roll back
		return fmt.Errorf("start change: %w", err)
	}
	if err := fn(&Tx{q: c}); err != nil {
		return err
	}
	if _, err := c.ExecContext(bg, `COMMIT`); err != nil {
		return fmt.Errorf("save change: %w", err)
	}
	committed = true
	return nil
}

func (s *Store) read() *Tx { return &Tx{q: s.db} }

// PutMember saves a member, replacing any row with the same ID. Members are
// never matched by name: two computers may share one, and a re-installed
// computer shows as a second entry until the person removes the old one.
func (s *Store) PutMember(m Member) error {
	return s.Update(func(tx *Tx) error { return tx.PutMember(m) })
}

// PutMember is Store.PutMember inside a transaction.
func (t *Tx) PutMember(m Member) error {
	if _, err := t.q.ExecContext(bg, `INSERT OR REPLACE INTO members (`+memberColumns+`) VALUES (?, ?, ?, ?, ?, ?)`,
		m.ID, m.Name, m.Fingerprint, m.Addr, m.AddedAt.Unix(), Millis(m.ChangedAt)); err != nil {
		return fmt.Errorf("save member: %w", err)
	}
	return nil
}

// Members returns every member, sorted by name.
func (s *Store) Members() ([]Member, error) { return s.read().Members() }

// Members is Store.Members inside a transaction.
func (t *Tx) Members() ([]Member, error) {
	rows, err := t.q.QueryContext(bg, `SELECT `+memberColumns+` FROM members ORDER BY name, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Member
	for rows.Next() {
		m, err := scanMember(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// MemberByFingerprint finds the member with a certificate fingerprint.
func (s *Store) MemberByFingerprint(fp string) (Member, bool, error) {
	m, err := scanMember(s.db.QueryRow(`SELECT `+memberColumns+` FROM members WHERE fingerprint = ?`, fp))
	if errors.Is(err, sql.ErrNoRows) {
		return Member{}, false, nil
	}
	if err != nil {
		return Member{}, false, err
	}
	return m, true, nil
}

// RemoveMember deletes a member. It returns ErrNoMember if there is none.
func (s *Store) RemoveMember(id string) error {
	return s.Update(func(tx *Tx) error {
		res, err := tx.q.ExecContext(bg, `DELETE FROM members WHERE id = ?`, id)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrNoMember
		}
		return nil
	})
}

// PutRemoval records a removal, replacing any earlier one for the same ID,
// and deletes the member with that ID in the same transaction.
func (s *Store) PutRemoval(r Removal) error {
	return s.Update(func(tx *Tx) error { return tx.PutRemoval(r) })
}

// PutRemoval is Store.PutRemoval inside a transaction.
func (t *Tx) PutRemoval(r Removal) error {
	if _, err := t.q.ExecContext(bg, `INSERT OR REPLACE INTO removals (id, fingerprint, removed_at) VALUES (?, ?, ?)`,
		r.ID, r.Fingerprint, Millis(r.RemovedAt)); err != nil {
		return fmt.Errorf("save removal: %w", err)
	}
	if _, err := t.q.ExecContext(bg, `DELETE FROM members WHERE id = ?`, r.ID); err != nil {
		return fmt.Errorf("save removal: %w", err)
	}
	return nil
}

// Removals returns every recorded removal, oldest first.
func (s *Store) Removals() ([]Removal, error) { return s.read().Removals() }

// Removals is Store.Removals inside a transaction.
func (t *Tx) Removals() ([]Removal, error) {
	rows, err := t.q.QueryContext(bg, `SELECT id, fingerprint, removed_at FROM removals ORDER BY removed_at, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Removal
	for rows.Next() {
		var r Removal
		var at int64
		if err := rows.Scan(&r.ID, &r.Fingerprint, &at); err != nil {
			return nil, err
		}
		r.RemovedAt = FromMillis(at)
		out = append(out, r)
	}
	return out, rows.Err()
}

// PruneRemovals forgets removals (of computers and of phones) made before the given time.
func (s *Store) PruneRemovals(before time.Time) error {
	return s.Update(func(tx *Tx) error { return tx.PruneRemovals(before) })
}

// PruneRemovals is Store.PruneRemovals inside a transaction.
func (t *Tx) PruneRemovals(before time.Time) error {
	if _, err := t.q.ExecContext(bg, `DELETE FROM removals WHERE removed_at < ?`, Millis(before)); err != nil {
		return err
	}
	_, err := t.q.ExecContext(bg, `DELETE FROM removed_phones WHERE removed_at < ?`, Millis(before))
	return err
}

// PoolSetting returns a setting shared by the whole pool and when it last
// changed, or "" and the zero time if it was never set. Pool settings are
// kept apart from the local settings table.
func (s *Store) PoolSetting(key string) (string, time.Time, error) { return s.read().PoolSetting(key) }

// PoolSetting is Store.PoolSetting inside a transaction.
func (t *Tx) PoolSetting(key string) (string, time.Time, error) {
	var v string
	var at int64
	err := t.q.QueryRowContext(bg, `SELECT value, changed_at FROM pool_settings WHERE key = ?`, key).Scan(&v, &at)
	if errors.Is(err, sql.ErrNoRows) {
		return "", time.Time{}, nil
	}
	if err != nil {
		return "", time.Time{}, err
	}
	return v, FromMillis(at), nil
}

// SetPoolSetting stores a pool-wide setting and when it changed.
func (s *Store) SetPoolSetting(key, value string, changedAt time.Time) error {
	return s.Update(func(tx *Tx) error { return tx.SetPoolSetting(key, value, changedAt) })
}

// SetPoolSetting is Store.SetPoolSetting inside a transaction.
func (t *Tx) SetPoolSetting(key, value string, changedAt time.Time) error {
	_, err := t.q.ExecContext(bg, `INSERT INTO pool_settings (key, value, changed_at) VALUES (?, ?, ?)
		ON CONFLICT (key) DO UPDATE SET value = excluded.value, changed_at = excluded.changed_at`,
		key, value, Millis(changedAt))
	return err
}

// Setting is Store.Setting (a local setting) inside a transaction.
func (t *Tx) Setting(key string) (string, error) {
	var v string
	err := t.q.QueryRowContext(bg, `SELECT value FROM settings WHERE key = ?`, key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return v, err
}

// Settings returns several local settings from one read, so they are all from
// the same moment. Keys never set are missing from the result.
func (s *Store) Settings(keys ...string) (map[string]string, error) {
	out := map[string]string{}
	if len(keys) == 0 {
		return out, nil
	}
	args := make([]any, len(keys))
	for i, k := range keys {
		args[i] = k
	}
	rows, err := s.db.QueryContext(bg, `SELECT key, value FROM settings WHERE key IN (?`+strings.Repeat(",?", len(keys)-1)+`)`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return nil, err
		}
		out[k] = v
	}
	return out, rows.Err()
}

// SetSetting is Store.SetSetting (a local setting) inside a transaction.
func (t *Tx) SetSetting(key, value string) error {
	_, err := t.q.ExecContext(bg, `INSERT INTO settings (key, value) VALUES (?, ?)
		ON CONFLICT (key) DO UPDATE SET value = excluded.value`, key, value)
	return err
}

// ForgetPool deletes every member, removal, phone and phone removal, and
// what an edition's own tables hold about the pool (Tables.Forget), for a
// computer that learns it was taken out of the pool (or leaves it).
// The phones' counts go with them; this computer's own apps keep theirs.
// Pool settings (the model in use) stay.
func (t *Tx) ForgetPool() error {
	if _, err := t.q.ExecContext(bg, `DELETE FROM members`); err != nil {
		return fmt.Errorf("forget pool: %w", err)
	}
	if _, err := t.q.ExecContext(bg, `DELETE FROM removals`); err != nil {
		return fmt.Errorf("forget pool: %w", err)
	}
	if _, err := t.q.ExecContext(bg, `DELETE FROM usage WHERE substr(grant_id, 1, 6) = 'phone:'`); err != nil {
		return fmt.Errorf("forget pool: %w", err)
	}
	tables := []string{"phones", "removed_phones"}
	for _, t := range extra {
		tables = append(tables, t.Forget...)
	}
	for _, table := range tables {
		if _, err := t.q.ExecContext(bg, `DELETE FROM `+table); err != nil {
			return fmt.Errorf("forget pool: %w", err)
		}
	}
	return nil
}
