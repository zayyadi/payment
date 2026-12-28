// Package kyc implements identity verification (BVN/NIN), the KYC tier model,
// and the policy gate that enforces tier limits and wallet freeze on money
// movement (PRD F-1 / F-8).
//
// Verification is delegated to a Provider: the production adapter talks to Smile
// ID, while a deterministic fake is used for development and tests. We never
// store the raw BVN/NIN — only the last four digits and the provider reference.
package kyc

import (
	"context"
	"errors"
	"time"

	"payments/internal/identity"
)

// Tier is a KYC level. Its daily money-movement limit rises with the tier.
type Tier int

const (
	TierUnverified Tier = 0
	Tier1          Tier = 1 // ₦50,000 / day
	Tier2          Tier = 2 // ₦500,000 / day
	Tier3          Tier = 3 // ₦5,000,000 / day
)

// DailyLimit returns the tier's daily limit in kobo (₦1 = 100 kobo).
func (t Tier) DailyLimit() int64 {
	switch t {
	case Tier1:
		return 5_000_000
	case Tier2:
		return 50_000_000
	case Tier3:
		return 500_000_000
	default:
		return 0
	}
}

// KYC status values stored on users.kyc_status.
const (
	StatusPending  = "PENDING"
	StatusVerified = "VERIFIED"
	StatusRejected = "REJECTED"
)

// IDType is a supported identity document.
type IDType string

const (
	IDTypeBVN IDType = "BVN"
	IDTypeNIN IDType = "NIN"
)

// Errors returned by the service and gate.
var (
	// ErrNotVerified means the provider could not verify the supplied documents.
	ErrNotVerified = errors.New("kyc: identity not verified")
	// ErrNoDocuments means neither a BVN nor a NIN was supplied.
	ErrNoDocuments = errors.New("kyc: no identity documents supplied")
)

// ValidationError describes a rejected input field.
type ValidationError struct {
	Field  string
	Reason string
}

func (e ValidationError) Error() string {
	return "kyc: invalid " + e.Field + ": " + e.Reason
}

// VerifyRequest asks a provider to verify one identity document.
type VerifyRequest struct {
	UserID    string
	IDType    IDType
	IDNumber  string
	FirstName string
	LastName  string
	DOB       string // YYYY-MM-DD, optional
}

// VerifyResult is a provider's verdict on one document.
type VerifyResult struct {
	Verified    bool
	ProviderRef string
	Reason      string
}

// Provider verifies identity documents. Implementations: SmileIDClient
// (production) and FakeProvider (dev/test).
type Provider interface {
	// Name identifies the provider in the verification audit trail.
	Name() string
	// Verify checks one document.
	Verify(ctx context.Context, req VerifyRequest) (VerifyResult, error)
}

// Verification is one audited document check. The raw number is never stored.
type Verification struct {
	ID          string
	UserID      string
	IDType      IDType
	IDLast4     string
	Provider    string
	ProviderRef string
	Status      string
	Tier        int
	Reason      string
	CreatedAt   time.Time
}

// Store persists verification records.
type Store interface {
	RecordVerification(ctx context.Context, v *Verification) error
}

// UserStore is the narrow slice of identity the KYC service needs.
type UserStore interface {
	UserByID(ctx context.Context, id string) (*identity.User, error)
	SetKYC(ctx context.Context, userID string, tier int, status string) error
}
