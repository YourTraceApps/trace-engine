package store

import (
	"context"
	"database/sql"
)

// Tables are tables an edition built on this gateway keeps in the state
// file beside the gateway's own. This module registers none.
type Tables struct {
	// Schema creates them; it runs each time a state file is opened, so
	// every statement is CREATE ... IF NOT EXISTS.
	Schema string
	// Forget names the ones emptied when this computer forgets its pool
	// (Tx.ForgetPool).
	Forget []string
}

var extra []Tables

// Register adds an edition's tables to every state file opened after it.
// Call it before Open.
func Register(t Tables) { extra = append(extra, t) }

// Q runs statements against the state file, for an edition's own tables.
type Q interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// Q is the transaction's connection, for an edition's own tables: inside
// Update it is part of that transaction.
func (t *Tx) Q() Q { return t.q }

// Read is a Tx that reads outside any transaction, for an edition's own
// tables.
func (s *Store) Read() *Tx { return s.read() }
