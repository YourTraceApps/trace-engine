package store

import (
	"errors"
	"slices"
	"time"
)

// The history behind the Activity page: which app was answered by which
// computer and when, and the jobs. Never what was asked.
const activitySchema = `CREATE TABLE IF NOT EXISTS answers (
	at   INTEGER NOT NULL,
	app  TEXT NOT NULL,
	by   TEXT NOT NULL,
	n    INTEGER NOT NULL,
	last INTEGER NOT NULL,
	PRIMARY KEY (at, app, by)
);
CREATE TABLE IF NOT EXISTS past_jobs (
	id      TEXT PRIMARY KEY,
	app     TEXT NOT NULL,
	started INTEGER NOT NULL,
	view    TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS uses (
	id       INTEGER PRIMARY KEY AUTOINCREMENT,
	kind     TEXT NOT NULL,
	app      TEXT NOT NULL,
	computer TEXT NOT NULL,
	began    INTEGER NOT NULL,
	ended    INTEGER NOT NULL DEFAULT 0
)`

// answerStep is how finely answers are kept: every day starts on one of
// these wherever the computer is, and years of them stay small.
const answerStep = 15 * 60

// Answers is how many answers a computer gave an app in one quarter hour.
type Answers struct {
	At      time.Time // when the quarter hour began
	App, By string
	N       int
	Last    time.Time
}

// PastJob is a job as it was last seen.
type PastJob struct {
	ID, App string
	Started time.Time
	View    string // the job as JSON
}

// AddAnswer counts one answer.
func (s *Store) AddAnswer(app, by string, at time.Time) error {
	t := at.Unix()
	_, err := s.db.Exec(`INSERT INTO answers (at, app, by, n, last) VALUES (?, ?, ?, 1, ?)
		ON CONFLICT (at, app, by) DO UPDATE SET n = n + 1, last = excluded.last`, t-t%answerStep, app, by, t)
	return err
}

// AnswersSince lists the answers from a time on, oldest first.
func (s *Store) AnswersSince(t time.Time) ([]Answers, error) {
	rows, err := s.db.Query(`SELECT at, app, by, n, last FROM answers WHERE at >= ? ORDER BY at`, t.Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Answers
	for rows.Next() {
		var a Answers
		var at, last int64
		if err := rows.Scan(&at, &a.App, &a.By, &a.N, &last); err != nil {
			return nil, err
		}
		a.At, a.Last = time.Unix(at, 0), time.Unix(last, 0)
		out = append(out, a)
	}
	return out, rows.Err()
}

// SaveJob keeps a job, in place of what was kept of it before.
func (s *Store) SaveJob(j PastJob) error {
	_, err := s.db.Exec(`INSERT INTO past_jobs (id, app, started, view) VALUES (?, ?, ?, ?)
		ON CONFLICT (id) DO UPDATE SET view = excluded.view`, j.ID, j.App, j.Started.Unix(), j.View)
	return err
}

// JobsSince lists the jobs started from a time on, newest first.
func (s *Store) JobsSince(t time.Time) ([]PastJob, error) {
	rows, err := s.db.Query(`SELECT id, app, started, view FROM past_jobs WHERE started >= ? ORDER BY started DESC, rowid DESC`, t.Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PastJob
	for rows.Next() {
		var j PastJob
		var at int64
		if err := rows.Scan(&j.ID, &j.App, &at, &j.View); err != nil {
			return nil, err
		}
		j.Started = time.Unix(at, 0)
		out = append(out, j)
	}
	return out, rows.Err()
}

// Use is one time the person used another computer: an app opened there, an
// app added to it, or its storage opened.
type Use struct {
	ID                  int64
	Kind, App, Computer string
	Began, Ended        time.Time // Ended is zero when it isn't known
}

// AddUse keeps one, and returns its ID for EndUse.
func (s *Store) AddUse(u Use) (int64, error) {
	r, err := s.db.Exec(`INSERT INTO uses (kind, app, computer, began) VALUES (?, ?, ?, ?)`, u.Kind, u.App, u.Computer, u.Began.Unix())
	if err != nil {
		return 0, err
	}
	return r.LastInsertId()
}

// EndUse says when one ended.
func (s *Store) EndUse(id int64, at time.Time) error {
	_, err := s.db.Exec(`UPDATE uses SET ended = ? WHERE id = ? AND ended = 0`, at.Unix(), id)
	return err
}

// UsesSince lists those begun from a time on, newest first.
func (s *Store) UsesSince(t time.Time) ([]Use, error) {
	rows, err := s.db.Query(`SELECT id, kind, app, computer, began, ended FROM uses WHERE began >= ? ORDER BY began DESC, id DESC`, t.Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Use
	for rows.Next() {
		var u Use
		var began, ended int64
		if err := rows.Scan(&u.ID, &u.Kind, &u.App, &u.Computer, &began, &ended); err != nil {
			return nil, err
		}
		u.Began = time.Unix(began, 0)
		if ended > 0 {
			u.Ended = time.Unix(ended, 0)
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// ClearActivity forgets every answer and use, and every job but those named.
func (s *Store) ClearActivity(keep []string) error {
	jobs, err := s.JobsSince(time.Unix(0, 0))
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`DELETE FROM answers`)
	_, e := s.db.Exec(`DELETE FROM uses`)
	err = errors.Join(err, e)
	for _, j := range jobs {
		if !slices.Contains(keep, j.ID) {
			_, e := s.db.Exec(`DELETE FROM past_jobs WHERE id = ?`, j.ID)
			err = errors.Join(err, e)
		}
	}
	return err
}
