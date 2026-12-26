package store

import (
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"time"
)

// ErrNoPhone means no phone in the pool matches.
var ErrNoPhone = errors.New("no such phone")

// PhoneKeyPrefix starts every phone key. App keys never work where phone keys
// do, and phone keys never work where app keys do.
const PhoneKeyPrefix = "sk-phone-"

// Phone is a phone allowed to use the pool. Like a member it is pool data:
// it is shared with every computer and merged last-change-wins. Only the hash
// of its key is kept.
type Phone struct {
	ID        string // 16 random hex characters
	Name      string
	KeyHash   string // SHA-256 hex of the key, as for app keys
	AddedBy   string // name of the computer that allowed it
	AddedAt   time.Time
	ChangedAt time.Time
}

// NewPhoneKey makes a phone key and its hash. The key is shown once; only the
// hash is stored.
func NewPhoneKey() (key, hash string) {
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		panic(fmt.Sprintf("random: %v", err))
	}
	key = PhoneKeyPrefix + base64.RawURLEncoding.EncodeToString(secret)
	return key, hashKey(key)
}

// NewPhoneID makes a phone ID: 16 random hex characters.
func NewPhoneID() string {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		panic(fmt.Sprintf("random: %v", err))
	}
	return hex.EncodeToString(b)
}

const phoneColumns = `id, name, key_hash, added_by, added_at, changed_at`

func scanPhone(row scanner) (Phone, error) {
	var p Phone
	var added, changed int64
	if err := row.Scan(&p.ID, &p.Name, &p.KeyHash, &p.AddedBy, &added, &changed); err != nil {
		return Phone{}, err
	}
	p.AddedAt = FromMillis(added)
	p.ChangedAt = FromMillis(changed)
	return p, nil
}

// PutPhone saves a phone, replacing any row with the same ID or key hash.
func (s *Store) PutPhone(p Phone) error {
	return s.Update(func(tx *Tx) error { return tx.PutPhone(p) })
}

// PutPhone is Store.PutPhone inside a transaction.
func (t *Tx) PutPhone(p Phone) error {
	if _, err := t.q.ExecContext(bg, `INSERT OR REPLACE INTO phones (`+phoneColumns+`) VALUES (?, ?, ?, ?, ?, ?)`,
		p.ID, p.Name, p.KeyHash, p.AddedBy, Millis(p.AddedAt), Millis(p.ChangedAt)); err != nil {
		return fmt.Errorf("save phone: %w", err)
	}
	return nil
}

// Phones returns every phone, sorted by name.
func (s *Store) Phones() ([]Phone, error) { return s.read().Phones() }

// Phones is Store.Phones inside a transaction.
func (t *Tx) Phones() ([]Phone, error) {
	rows, err := t.q.QueryContext(bg, `SELECT `+phoneColumns+` FROM phones ORDER BY name, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Phone
	for rows.Next() {
		p, err := scanPhone(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// PhoneByKey finds the phone a key belongs to.
func (s *Store) PhoneByKey(key string) (Phone, bool, error) {
	p, err := scanPhone(s.db.QueryRow(`SELECT `+phoneColumns+` FROM phones WHERE key_hash = ?`, hashKey(key)))
	if errors.Is(err, sql.ErrNoRows) {
		return Phone{}, false, nil
	}
	if err != nil {
		return Phone{}, false, err
	}
	return p, true, nil
}

// PutPhoneRemoval records that a phone was taken out, so the removal spreads
// and a stale list cannot bring it back. Removal.Fingerprint holds the key
// hash. Phones with that ID or key hash are deleted in the same transaction.
func (s *Store) PutPhoneRemoval(r Removal) error {
	return s.Update(func(tx *Tx) error { return tx.PutPhoneRemoval(r) })
}

// PutPhoneRemoval is Store.PutPhoneRemoval inside a transaction.
func (t *Tx) PutPhoneRemoval(r Removal) error {
	if _, err := t.q.ExecContext(bg, `INSERT OR REPLACE INTO removed_phones (id, key_hash, removed_at) VALUES (?, ?, ?)`,
		r.ID, r.Fingerprint, Millis(r.RemovedAt)); err != nil {
		return fmt.Errorf("save phone removal: %w", err)
	}
	// A removed phone's counts go with it: nobody it can be counted to is
	// left, and its history matters to nobody now.
	if _, err := t.q.ExecContext(bg, `DELETE FROM usage WHERE grant_id = 'phone:' || ?
		OR grant_id IN (SELECT 'phone:' || id FROM phones WHERE key_hash = ?)`, r.ID, r.Fingerprint); err != nil {
		return fmt.Errorf("save phone removal: %w", err)
	}
	// By ID and by key hash: a row under another ID with the same key is the
	// same grant, and must not keep the revoked key working.
	if _, err := t.q.ExecContext(bg, `DELETE FROM phones WHERE id = ? OR key_hash = ?`, r.ID, r.Fingerprint); err != nil {
		return fmt.Errorf("save phone removal: %w", err)
	}
	return nil
}

// DeletePhone deletes the phone with an ID, without recording a removal.
func (t *Tx) DeletePhone(id string) error {
	_, err := t.q.ExecContext(bg, `DELETE FROM phones WHERE id = ?`, id)
	return err
}

// PhoneRemovals returns every recorded phone removal, oldest first.
func (s *Store) PhoneRemovals() ([]Removal, error) { return s.read().PhoneRemovals() }

// PhoneRemovals is Store.PhoneRemovals inside a transaction.
func (t *Tx) PhoneRemovals() ([]Removal, error) {
	rows, err := t.q.QueryContext(bg, `SELECT id, key_hash, removed_at FROM removed_phones ORDER BY removed_at, id`)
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

// PhoneRemovedByKey reports whether a key belongs to a removed phone.
func (s *Store) PhoneRemovedByKey(key string) (bool, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM removed_phones WHERE key_hash = ?`, hashKey(key)).Scan(&n)
	return n > 0, err
}
