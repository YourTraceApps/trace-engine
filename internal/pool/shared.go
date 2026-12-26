package pool

import (
	"encoding/json"
	"net"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"aigate/internal/store"
)

const (
	// RemovalKeep is how long a removal is remembered and passed on. After
	// that a member that was away the whole time could bring a removed
	// computer back.
	RemovalKeep = 30 * 24 * time.Hour

	// ModelInUseKey is the pool setting holding the model the pool uses.
	ModelInUseKey = "model_in_use"
	// LocalModelKey is the local setting holding this computer's own choice,
	// used when there is no pool.
	LocalModelKey = "default_model"
	// JoinedAtKey is the pool setting whose time is when this computer last
	// joined a pool through a welcome. It is this computer's own and is not
	// passed on.
	JoinedAtKey = "joined_at"
)

// Shared is the state every member of a pool holds and passes on: who is in
// the pool, who was taken out, and the model in use. Each part carries the
// time it last changed, and the latest change wins.
type Shared struct {
	Members        []store.Member
	Removals       []store.Removal
	Phones         []store.Phone
	PhoneRemovals  []store.Removal // Fingerprint holds the phone's key hash
	ModelInUse     string
	ModelChangedAt time.Time
}

type wirePhone struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	KeyHash   string `json:"key_hash"`
	AddedBy   string `json:"added_by"`
	AddedAt   int64  `json:"added_at"`   // Unix milliseconds
	ChangedAt int64  `json:"changed_at"` // Unix milliseconds
}

type wireRemoval struct {
	ID          string `json:"id"`
	Fingerprint string `json:"fingerprint"`
	RemovedAt   int64  `json:"removed_at"` // Unix milliseconds
}

type wireShared struct {
	Members        []wireMember  `json:"members"`
	Removals       []wireRemoval `json:"removals"`
	Phones         []wirePhone   `json:"phones"`
	PhoneRemovals  []wireRemoval `json:"phone_removals"`
	ModelInUse     string        `json:"model_in_use"`
	ModelChangedAt int64         `json:"model_changed_at"` // Unix milliseconds
}

func toWireMember(m store.Member) wireMember {
	return wireMember{ID: m.ID, Name: m.Name, Fingerprint: m.Fingerprint, Addr: m.Addr, ChangedAt: store.Millis(m.ChangedAt)}
}

func toWireRemoval(r store.Removal) wireRemoval {
	return wireRemoval{ID: r.ID, Fingerprint: r.Fingerprint, RemovedAt: store.Millis(r.RemovedAt)}
}

func fromWireRemovals(in []wireRemoval) []store.Removal {
	out := make([]store.Removal, 0, len(in))
	for _, r := range in {
		out = append(out, store.Removal{ID: r.ID, Fingerprint: r.Fingerprint, RemovedAt: store.FromMillis(r.RemovedAt)})
	}
	return out
}

// MarshalJSON sends times as Unix milliseconds, the precision they are
// stored and compared at.
func (s Shared) MarshalJSON() ([]byte, error) {
	w := wireShared{Members: []wireMember{}, Removals: []wireRemoval{},
		Phones: []wirePhone{}, PhoneRemovals: []wireRemoval{},
		ModelInUse: s.ModelInUse, ModelChangedAt: store.Millis(s.ModelChangedAt)}
	for _, m := range s.Members {
		w.Members = append(w.Members, toWireMember(m))
	}
	for _, r := range s.Removals {
		w.Removals = append(w.Removals, toWireRemoval(r))
	}
	for _, p := range s.Phones {
		w.Phones = append(w.Phones, wirePhone{ID: p.ID, Name: p.Name, KeyHash: p.KeyHash, AddedBy: p.AddedBy,
			AddedAt: store.Millis(p.AddedAt), ChangedAt: store.Millis(p.ChangedAt)})
	}
	for _, r := range s.PhoneRemovals {
		w.PhoneRemovals = append(w.PhoneRemovals, toWireRemoval(r))
	}
	return json.Marshal(w)
}

// UnmarshalJSON reads what MarshalJSON wrote. Nothing is checked here; Merge
// checks every entry.
func (s *Shared) UnmarshalJSON(b []byte) error {
	var w wireShared
	if err := json.Unmarshal(b, &w); err != nil {
		return err
	}
	*s = Shared{ModelInUse: w.ModelInUse, ModelChangedAt: store.FromMillis(w.ModelChangedAt),
		Removals: fromWireRemovals(w.Removals), PhoneRemovals: fromWireRemovals(w.PhoneRemovals)}
	for _, p := range w.Phones {
		s.Phones = append(s.Phones, store.Phone{ID: p.ID, Name: p.Name, KeyHash: p.KeyHash, AddedBy: p.AddedBy,
			AddedAt: store.FromMillis(p.AddedAt), ChangedAt: store.FromMillis(p.ChangedAt)})
	}
	for _, m := range w.Members {
		s.Members = append(s.Members, store.Member{ID: m.ID, Name: m.Name, Fingerprint: m.Fingerprint,
			Addr: m.Addr, ChangedAt: store.FromMillis(m.ChangedAt)})
	}
	return nil
}

// FutureSlack is how far ahead of this computer's clock an incoming time
// may be. Later times are taken as now, so a computer with its clock set
// ahead cannot win every change until real time catches up.
const FutureSlack = 5 * time.Minute

// LoadShared reads this computer's copy of the shared state, first forgetting
// removals older than RemovalKeep. It reads in one Update, so the parts fit
// together.
func LoadShared(st *store.Store) (Shared, error) {
	var sh Shared
	err := st.Update(func(tx *store.Tx) error {
		if err := tx.PruneRemovals(time.Now().Add(-RemovalKeep)); err != nil {
			return err
		}
		var err error
		if sh.Members, err = tx.Members(); err != nil {
			return err
		}
		if sh.Removals, err = tx.Removals(); err != nil {
			return err
		}
		if sh.Phones, err = tx.Phones(); err != nil {
			return err
		}
		if sh.PhoneRemovals, err = tx.PhoneRemovals(); err != nil {
			return err
		}
		sh.ModelInUse, sh.ModelChangedAt, err = tx.PoolSetting(ModelInUseKey)
		return err
	})
	if err != nil {
		return Shared{}, err
	}
	return sh, nil
}

// clampTime takes a time from another computer more than FutureSlack ahead
// of now as now, and keeps it to the millisecond.
func clampTime(t, now time.Time) time.Time {
	if t.After(now.Add(FutureSlack)) {
		t = now
	}
	return stamp(t)
}

// stamp keeps a time to the millisecond, in UTC, as stored and sent.
func stamp(t time.Time) time.Time { return store.FromMillis(store.Millis(t)) }

// validEntry reports whether an ID and fingerprint from another computer fit
// together: a well-formed fingerprint whose first 16 characters are the ID.
func validEntry(id, fp string) bool {
	return isFingerprint(fp) && id == fp[:16]
}

// Merge folds another member's shared state into this computer's store. The
// latest change wins:
//
//   - A member is added or updated if its ChangedAt is newer than this
//     store's copy and newer than any removal of that ID.
//   - A removal wins over a member with an older or equal ChangedAt, and is
//     stored. A removal is only undone by a strictly newer member change.
//   - A removal of selfID is reported as removedSelf, unless the same state
//     lists this computer with a newer change or the removal is not newer
//     than this computer's latest join (JoinedAtKey). It is not stored, and
//     this computer is never added as its own member.
//   - The model in use is taken if its ChangedAt is newer.
//
// Incoming times more than FutureSlack ahead of now are taken as now.
// Entries whose ID is not the start of their fingerprint, with a bad name or
// address, or removals older than RemovalKeep, are dropped. Everything is
// read and written in one Update, so no other change to the shared state can
// land between a decision and its write. changed reports whether the store
// changed.
func Merge(st *store.Store, selfID string, in Shared, now time.Time) (changed bool, removedSelf bool, err error) {
	err = st.Update(func(tx *store.Tx) error {
		var err error
		changed, removedSelf, err = mergeTx(tx, selfID, in, now, noExtension{})
		return err
	})
	if err != nil {
		return false, false, err
	}
	return changed, removedSelf, nil
}

func mergeTx(tx *store.Tx, selfID string, in Shared, now time.Time, x Extension) (changed bool, removedSelf bool, err error) {
	roster, err := x.RosterTx(tx)
	if err != nil {
		return false, false, err
	}
	return mergeWithTx(tx, selfID, in, now, x, roster, "")
}

// mergeWithTx is mergeTx given the extension's roster (nil without one).
// With a roster only its keeper changes who is allowed: a removal of a
// computer or phone the roster lists is not taken, nor a change to a
// listed phone's key, nor the model in use, which the keeper holds. The
// one exception is a computer's removal of itself heard from that computer
// (sender, the member whose heartbeat this is): its certificate proves it.
// Without a roster, members, removals, phones and the model are merged by
// their change times alone.
func mergeWithTx(tx *store.Tx, selfID string, in Shared, now time.Time, x Extension, roster Roster, sender string) (changed bool, removedSelf bool, err error) {
	when := func(t time.Time) time.Time { return clampTime(t, now) }
	inBiz := roster != nil
	listedComputer := func(id string) bool {
		return inBiz && roster.Computer(id)
	}
	recPhone := func(id string) (keyHash string, listed bool) {
		if !inBiz {
			return "", false
		}
		return roster.Phone(id)
	}
	_, joinedAt, err := tx.PoolSetting(JoinedAtKey)
	if err != nil {
		return false, false, err
	}

	locals, err := tx.Members()
	if err != nil {
		return false, false, err
	}
	members := map[string]store.Member{}
	for _, m := range locals {
		members[m.ID] = m
	}
	stored, err := tx.Removals()
	if err != nil {
		return false, false, err
	}
	removals := map[string]time.Time{}
	for _, r := range stored {
		removals[r.ID] = r.RemovedAt
	}

	// The newest entry for this computer, if the other side lists it.
	var selfChanged time.Time
	for _, m := range in.Members {
		if m.ID == selfID && validEntry(m.ID, m.Fingerprint) && when(m.ChangedAt).After(selfChanged) {
			selfChanged = when(m.ChangedAt)
		}
	}

	cutoff := now.Add(-RemovalKeep)
	for _, r := range in.Removals {
		if !validEntry(r.ID, r.Fingerprint) {
			continue
		}
		at := when(r.RemovedAt)
		if at.IsZero() || at.Before(cutoff) {
			continue
		}
		if r.ID == selfID {
			// A removal older than this computer's latest join is from
			// before it was added again.
			if !at.Before(selfChanged) && at.After(joinedAt) {
				removedSelf = true
			}
			continue
		}
		if prev, ok := removals[r.ID]; ok && !at.After(prev) {
			continue
		}
		if listedComputer(r.ID) && r.ID != sender {
			continue // not the roster keeper's
		}
		if m, ok := members[r.ID]; ok && (m.ChangedAt.After(at) || m.Fingerprint != r.Fingerprint) {
			continue // re-added after this removal, or not the same computer
		}
		if err := tx.PutRemoval(store.Removal{ID: r.ID, Fingerprint: r.Fingerprint, RemovedAt: at}); err != nil {
			return false, false, err
		}
		if err := x.MemberRemovedTx(tx, r.ID); err != nil {
			return false, false, err
		}
		removals[r.ID] = at
		delete(members, r.ID)
		changed = true
	}

	for _, m := range in.Members {
		if m.ID == selfID || !validEntry(m.ID, m.Fingerprint) {
			continue
		}
		name, ok := cleanName(m.Name)
		if !ok || !validAddr(m.Addr) {
			continue
		}
		at := when(m.ChangedAt)
		if rem, ok := removals[m.ID]; ok && !at.After(rem) {
			continue
		}
		local, have := members[m.ID]
		if have && !at.After(local.ChangedAt) {
			continue
		}
		next := store.Member{ID: m.ID, Name: name, Fingerprint: m.Fingerprint, Addr: m.Addr,
			AddedAt: now, ChangedAt: at}
		if have {
			next.AddedAt = local.AddedAt
		}
		if err := tx.PutMember(next); err != nil {
			return false, false, err
		}
		members[m.ID] = next
		changed = true
	}

	phonesChanged, err := mergePhones(tx, in, when, cutoff, recPhone)
	if err != nil {
		return false, false, err
	}
	changed = changed || phonesChanged

	if inBiz {
		// The roster's keeper holds the model in use; the pool setting is
		// left as it is.
		return changed, removedSelf, nil
	}
	modelChanged, err := mergeModel(tx, in.ModelInUse, when(in.ModelChangedAt), now)
	if err != nil {
		return false, false, err
	}
	return changed || modelChanged, removedSelf, nil
}

// mergePhones applies the member rules to phones: a phone is added or
// updated if its ChangedAt is newer than this store's copy and than any
// removal of it; a removal beats an older or equal change and is stored.
// Phones have no ID-from-fingerprint check, but a phone or removal whose key
// hash is not 64 hex characters is dropped.
//
// With a roster it decides, not the order grants arrive in. recPhone gives
// the roster's key hash for a phone ID it lists. For a listed phone: no
// removal is taken, by its ID or its key; a grant with another key than
// the roster's is never taken; and the grant with the roster's key is
// taken whatever its time and whatever is stored, replacing a forged row
// that came first. Without a roster recPhone lists nothing.
func mergePhones(tx *store.Tx, in Shared, when func(time.Time) time.Time, cutoff time.Time, recPhone func(id string) (string, bool)) (bool, error) {
	listed := func(id string) bool { _, ok := recPhone(id); return ok }
	// rightful reports whether the row under id with key hash h is the
	// one the roster names.
	rightful := func(id, h string) bool { rh, ok := recPhone(id); return ok && rh != "" && rh == h }
	changed := false
	locals, err := tx.Phones()
	if err != nil {
		return false, err
	}
	phones := map[string]store.Phone{} // by ID
	byHash := map[string]string{}      // key hash -> ID
	for _, p := range locals {
		phones[p.ID] = p
		byHash[p.KeyHash] = p.ID
	}
	stored, err := tx.PhoneRemovals()
	if err != nil {
		return false, err
	}
	removals := map[string]time.Time{}    // by phone ID
	removedHash := map[string]time.Time{} // by key hash
	for _, r := range stored {
		removals[r.ID] = r.RemovedAt
		if r.RemovedAt.After(removedHash[r.Fingerprint]) {
			removedHash[r.Fingerprint] = r.RemovedAt
		}
	}

	inRemovals, inPhones := in.PhoneRemovals, in.Phones
	if len(inRemovals) > MaxPhonesPerMerge {
		inRemovals = inRemovals[:MaxPhonesPerMerge]
	}
	if len(inPhones) > MaxPhonesPerMerge {
		inPhones = inPhones[:MaxPhonesPerMerge]
	}

	for _, r := range inRemovals {
		if !validPhoneID(r.ID) || !isFingerprint(r.Fingerprint) {
			continue
		}
		at := when(r.RemovedAt)
		if at.IsZero() || at.Before(cutoff) {
			continue
		}
		if prev, ok := removals[r.ID]; ok && !at.After(prev) {
			continue
		}
		if listed(r.ID) {
			continue // not the roster keeper's
		}
		if id, ok := byHash[r.Fingerprint]; ok && rightful(id, r.Fingerprint) {
			continue // would take a listed phone's grant
		}
		if p, ok := phones[r.ID]; ok && (p.ChangedAt.After(at) || p.KeyHash != r.Fingerprint) {
			continue // changed after this removal, or not the same phone
		}
		// A row under another ID with the same key is the same phone.
		if id, ok := byHash[r.Fingerprint]; ok && phones[id].ChangedAt.After(at) {
			continue
		}
		if err := tx.PutPhoneRemoval(store.Removal{ID: r.ID, Fingerprint: r.Fingerprint, RemovedAt: at}); err != nil {
			return false, err
		}
		removals[r.ID] = at
		if at.After(removedHash[r.Fingerprint]) {
			removedHash[r.Fingerprint] = at
		}
		if old, ok := phones[r.ID]; ok {
			delete(byHash, old.KeyHash)
			delete(phones, r.ID)
		}
		if id, ok := byHash[r.Fingerprint]; ok {
			delete(phones, id)
			delete(byHash, r.Fingerprint)
		}
		changed = true
	}

	for _, p := range inPhones {
		if !validPhoneID(p.ID) || !isFingerprint(p.KeyHash) {
			continue
		}
		name, ok := cleanName(p.Name)
		if !ok {
			continue
		}
		addedBy, _ := cleanName(p.AddedBy)
		at := when(p.ChangedAt)
		local, have := phones[p.ID]
		if listed(p.ID) && !rightful(p.ID, p.KeyHash) {
			continue // not the key the roster names for this phone
		}
		// The roster's own grant replaces whatever row is here, whenever
		// it arrives. A row already holding its key changes as usual.
		named := listed(p.ID) && (!have || local.KeyHash != p.KeyHash)
		if !named {
			if rem, ok := removals[p.ID]; ok && !at.After(rem) {
				continue
			}
			if rem, ok := removedHash[p.KeyHash]; ok && !at.After(rem) {
				continue
			}
			if have && !at.After(local.ChangedAt) {
				continue
			}
		}
		// A local row with the same key under another ID is the same phone:
		// it is replaced only by a strictly newer change, never when it is
		// the row the roster names, and always by the roster's own.
		otherID, clash := byHash[p.KeyHash]
		if clash && otherID == p.ID {
			clash = false
		}
		if clash && !named && (!at.After(phones[otherID].ChangedAt) || rightful(otherID, p.KeyHash)) {
			continue
		}
		next := store.Phone{ID: p.ID, Name: name, KeyHash: p.KeyHash, AddedBy: addedBy,
			AddedAt: when(p.AddedAt), ChangedAt: at}
		if have {
			next.AddedAt = local.AddedAt
		}
		if clash {
			if err := tx.DeletePhone(otherID); err != nil {
				return false, err
			}
			delete(phones, otherID)
		}
		if have {
			delete(byHash, local.KeyHash)
		}
		if err := tx.PutPhone(next); err != nil {
			return false, err
		}
		phones[p.ID] = next
		byHash[p.KeyHash] = p.ID
		changed = true
	}
	return changed, nil
}

// MaxPhonesPerMerge bounds the phones, and the phone removals, taken from
// another computer in one merge; the excess is dropped. 300 of each, with
// a realistic member list, fits the heartbeat body cap (maxStatusBytes).
const MaxPhonesPerMerge = 300

var phoneIDRe = regexp.MustCompile(`^[0-9a-f]{16}$`)

func validPhoneID(id string) bool { return phoneIDRe.MatchString(id) }

// MaxModelName bounds a model name taken from another computer.
const MaxModelName = 256

// ValidModelName reports whether a model name from another computer may be
// used: not empty, at most MaxModelName bytes, valid UTF-8 and no control
// characters. Status model names and the model in use follow the same rule.
func ValidModelName(name string) bool {
	if name == "" || len(name) > MaxModelName || !utf8.ValidString(name) {
		return false
	}
	for _, r := range name {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

// mergeModel takes the model in use if it changed more recently than this
// store's copy and is a valid name (else the current one is kept). If there is still no pool value afterwards, this computer's
// own choice is copied in, dated now. The model taken is also kept as the
// local choice, so it stays if the pool goes away.
func mergeModel(tx *store.Tx, model string, at, now time.Time) (bool, error) {
	_, cur, err := tx.PoolSetting(ModelInUseKey)
	if err != nil {
		return false, err
	}
	if !at.IsZero() && at.After(cur) && ValidModelName(model) {
		if err := tx.SetPoolSetting(ModelInUseKey, model, at); err != nil {
			return false, err
		}
		return true, tx.SetSetting(LocalModelKey, model)
	}
	if cur.IsZero() {
		return seedModel(tx, now)
	}
	return false, nil
}

// SeedModelInUse copies this computer's own model choice into the pool
// setting, dated now, if the pool has no value yet and there is a choice to
// copy. It reports whether it did. (A choice made since this version is
// always written to the pool setting too; this covers older state files.)
func SeedModelInUse(st *store.Store) (bool, error) {
	var seeded bool
	err := st.Update(func(tx *store.Tx) error {
		var err error
		seeded, err = seedModel(tx, time.Now())
		return err
	})
	return seeded, err
}

func seedModel(tx *store.Tx, now time.Time) (bool, error) {
	_, cur, err := tx.PoolSetting(ModelInUseKey)
	if err != nil || !cur.IsZero() {
		return false, err
	}
	local, err := tx.Setting(LocalModelKey)
	if err != nil || local == "" {
		return false, err
	}
	return true, tx.SetPoolSetting(ModelInUseKey, local, stamp(now))
}

// SetModelInUse records a model the person chose on this computer: as its
// own choice and as the pool setting, dated now, whether or not it is in a
// pool, so the latest choice is always the pool value and spreads when the
// computer next pairs or talks to a member.
func SetModelInUse(st *store.Store, model string, now time.Time) error {
	model = CanonicalModel(model)
	return st.Update(func(tx *store.Tx) error {
		if err := tx.SetSetting(LocalModelKey, model); err != nil {
			return err
		}
		return tx.SetPoolSetting(ModelInUseKey, model, stamp(now))
	})
}

// validAddr accepts an empty address (not known yet) or a host:port.
func validAddr(addr string) bool {
	if addr == "" {
		return true
	}
	h, p, err := net.SplitHostPort(addr)
	return err == nil && h != "" && p != ""
}

// CanonicalModel is the name Ollama stores model under: with ":latest"
// added when the last part of the path has no tag, so "llama3" and
// "llama3:latest" are the same model (the parse llamacpp uses to find the
// file). A name that would no longer be valid is returned as it was.
func CanonicalModel(name string) string {
	if name == "" || strings.LastIndex(name, ":") > strings.LastIndex(name, "/") {
		return name
	}
	if c := name + ":latest"; ValidModelName(c) {
		return c
	}
	return name
}
