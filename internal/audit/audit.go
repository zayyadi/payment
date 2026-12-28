// Package audit implements an append-only, hash-chained log of administrative
// actions (PRD F-8 / N-14). Each entry commits to the previous entry's hash, so
// deleting or altering a row is detectable by Verify.
package audit

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"payments/internal/platform/db"
)

// ErrChainBroken means the stored log is no longer a valid hash chain.
var ErrChainBroken = errors.New("audit: hash chain is broken")

// Entry is one audited action.
type Entry struct {
	ID        int64     `json:"id"`
	Actor     string    `json:"actor"`  // who performed the action (user id)
	Action    string    `json:"action"` // e.g. wallet.freeze, payment.reverse
	Reason    string    `json:"reason,omitempty"`
	Target    string    `json:"target,omitempty"` // the id acted on (user id / payment id)
	Detail    string    `json:"detail,omitempty"` // free-form; stored as JSON string
	PrevHash  string    `json:"prev_hash"`
	Hash      string    `json:"hash"`
	CreatedAt time.Time `json:"created_at"`
}

// Store persists and verifies the audit log.
type Store interface {
	// Record appends an entry in its own transaction.
	Record(ctx context.Context, e Entry) (Entry, error)
	// RecordWith appends an entry inside the caller's transaction, so an admin
	// action and its audit trail commit together. q must be a transaction.
	RecordWith(ctx context.Context, q db.Querier, e Entry) (Entry, error)
	// List returns the most recent entries, newest first.
	List(ctx context.Context, limit int) ([]Entry, error)
	// Verify walks the whole chain and returns ErrChainBroken on any tampering.
	Verify(ctx context.Context) error
}

// ComputeHash is the hash committed for an entry. It binds the previous hash and
// every meaningful field, so a change to any of them breaks the chain.
func ComputeHash(prev, actor, action, reason, target, detail string, at time.Time) string {
	h := sha256.New()
	fmt.Fprintf(h, "%s|%s|%s|%s|%s|%s|%d", prev, actor, action, reason, target, detail, at.UnixNano())
	return hex.EncodeToString(h.Sum(nil))
}
