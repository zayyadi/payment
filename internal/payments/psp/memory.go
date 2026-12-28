package psp

import (
	"context"
	"sync/atomic"
)

// MemoryClient is an in-memory Client for local development and tests. It never
// touches the network and proves the psp.Client seam: selecting it requires no
// change to the payments domain. Select it with PSP_PROVIDER=memory.
type MemoryClient struct {
	charges         atomic.Int64
	verifies        atomic.Int64
	transfers       atomic.Int64
	verifyTransfers atomic.Int64
	indeterminate   atomic.Bool
}

// NewMemoryClient builds a MemoryClient where charges succeed, payouts start
// pending, and verify calls report success.
func NewMemoryClient() *MemoryClient { return &MemoryClient{} }

// SetIndeterminate makes Charge/Transfer return ErrIndeterminate (test/dev knob).
func (c *MemoryClient) SetIndeterminate(v bool) { c.indeterminate.Store(v) }

// Charge records a successful charge.
func (c *MemoryClient) Charge(_ context.Context, req ChargeRequest) (ChargeResult, error) {
	c.charges.Add(1)
	if c.indeterminate.Load() {
		return ChargeResult{Status: StatusUnknown, Reference: req.Reference}, ErrIndeterminate
	}
	return ChargeResult{Status: StatusSucceeded, Reference: req.Reference, ProviderRef: "mem_charge"}, nil
}

// Verify reports the charge as succeeded.
func (c *MemoryClient) Verify(_ context.Context, reference string) (ChargeResult, error) {
	c.verifies.Add(1)
	return ChargeResult{Status: StatusSucceeded, Reference: reference}, nil
}

// Transfer accepts a payout (pending; VerifyTransfer settles it).
func (c *MemoryClient) Transfer(_ context.Context, req TransferRequest) (TransferResult, error) {
	c.transfers.Add(1)
	if c.indeterminate.Load() {
		return TransferResult{Status: StatusUnknown, Reference: req.Reference}, ErrIndeterminate
	}
	return TransferResult{Status: StatusPending, Reference: req.Reference, ProviderRef: "mem_transfer"}, nil
}

// VerifyTransfer reports the payout as succeeded.
func (c *MemoryClient) VerifyTransfer(_ context.Context, reference string) (TransferResult, error) {
	c.verifyTransfers.Add(1)
	return TransferResult{Status: StatusSucceeded, Reference: reference}, nil
}
