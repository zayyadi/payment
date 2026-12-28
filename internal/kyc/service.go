package kyc

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"regexp"
	"time"

	"payments/internal/identity"
)

// Service verifies identity documents and updates the user's KYC tier.
type Service struct {
	users    UserStore
	store    Store
	provider Provider
	now      func() time.Time
	newID    func() string
}

// Option customises the service (used in tests).
type Option func(*Service)

// WithClock overrides the time source.
func WithClock(now func() time.Time) Option { return func(s *Service) { s.now = now } }

// NewService wires a KYC service.
func NewService(users UserStore, store Store, provider Provider, opts ...Option) *Service {
	s := &Service{users: users, store: store, provider: provider, now: time.Now, newID: newKYCID}
	for _, opt := range opts {
		opt(s)
	}
	return s
}

// SubmitInput is a KYC submission. At least one of BVN/NIN is required.
type SubmitInput struct {
	UserID    string
	BVN       string
	NIN       string
	FirstName string
	LastName  string
	DOB       string // YYYY-MM-DD, optional
}

// Submit verifies the supplied documents and upgrades the user's tier:
//   - one document verified  -> Tier 1 (₦50k/day)
//   - BVN + NIN both verified -> Tier 2 (₦500k/day)
//   - any document rejected   -> ErrNotVerified, tier unchanged
//
// Tier 3 (₦5M/day) is an administrative upgrade and is never granted here.
func (s *Service) Submit(ctx context.Context, in SubmitInput) (*identity.User, error) {
	docs, err := identityDocs(in)
	if err != nil {
		return nil, err
	}

	current, err := s.users.UserByID(ctx, in.UserID)
	if err != nil {
		return nil, err
	}

	outcomes := make([]verificationOutcome, 0, len(docs))
	allVerified := true
	var reason string
	for _, d := range docs {
		req := VerifyRequest{
			UserID:    in.UserID,
			IDType:    d.idType,
			IDNumber:  d.number,
			FirstName: in.FirstName,
			LastName:  in.LastName,
			DOB:       in.DOB,
		}
		res, verr := s.provider.Verify(ctx, req)
		if verr != nil {
			return nil, fmt.Errorf("kyc: provider %s: %w", s.provider.Name(), verr)
		}
		if !res.Verified {
			allVerified = false
			if reason == "" {
				reason = res.Reason
			}
		}
		outcomes = append(outcomes, verificationOutcome{req: req, res: res})
	}

	if !allVerified {
		// Keep an already-verified user's tier; only an unverified user becomes
		// REJECTED.
		tier, status := current.KYCTier, current.KYCStatus
		if tier <= 0 {
			status = StatusRejected
		}
		if err := s.recordOutcomes(ctx, outcomes, tier); err != nil {
			return nil, err
		}
		if err := s.users.SetKYC(ctx, in.UserID, tier, status); err != nil {
			return nil, err
		}
		return nil, fmt.Errorf("%w: %s", ErrNotVerified, reason)
	}

	granted := int(Tier1)
	if len(docs) >= 2 {
		granted = int(Tier2)
	}
	if granted > int(Tier3) {
		granted = int(Tier3)
	}
	if current.KYCTier > granted {
		granted = current.KYCTier // never downgrade
	}

	if err := s.recordOutcomes(ctx, outcomes, granted); err != nil {
		return nil, err
	}
	if err := s.users.SetKYC(ctx, in.UserID, granted, StatusVerified); err != nil {
		return nil, err
	}
	return s.users.UserByID(ctx, in.UserID)
}

// verificationOutcome pairs a document request with the provider's verdict.
type verificationOutcome struct {
	req VerifyRequest
	res VerifyResult
}

func (s *Service) recordOutcomes(ctx context.Context, outcomes []verificationOutcome, tier int) error {
	if s.store == nil {
		return nil
	}
	for _, o := range outcomes {
		status := StatusRejected
		if o.res.Verified {
			status = StatusVerified
		}
		if err := s.store.RecordVerification(ctx, &Verification{
			ID:          s.newID(),
			UserID:      o.req.UserID,
			IDType:      o.req.IDType,
			IDLast4:     last4(o.req.IDNumber),
			Provider:    s.provider.Name(),
			ProviderRef: o.res.ProviderRef,
			Status:      status,
			Tier:        tier,
			Reason:      o.res.Reason,
			CreatedAt:   s.now(),
		}); err != nil {
			return err
		}
	}
	return nil
}

// --- validation -------------------------------------------------------------

type doc struct {
	idType IDType
	number string
}

var idNumberRe = regexp.MustCompile(`^\d{11}$`)

func identityDocs(in SubmitInput) ([]doc, error) {
	var docs []doc
	if in.BVN != "" {
		if !idNumberRe.MatchString(in.BVN) {
			return nil, ValidationError{Field: "bvn", Reason: "must be 11 digits"}
		}
		docs = append(docs, doc{idType: IDTypeBVN, number: in.BVN})
	}
	if in.NIN != "" {
		if !idNumberRe.MatchString(in.NIN) {
			return nil, ValidationError{Field: "nin", Reason: "must be 11 digits"}
		}
		docs = append(docs, doc{idType: IDTypeNIN, number: in.NIN})
	}
	if len(docs) == 0 {
		return nil, ErrNoDocuments
	}
	return docs, nil
}

func last4(s string) string {
	if len(s) <= 4 {
		return s
	}
	return s[len(s)-4:]
}

func newKYCID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("kyv_%d", time.Now().UnixNano())
	}
	return "kyv_" + hex.EncodeToString(b[:])
}
