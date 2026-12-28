package kyc

import (
	"context"
	"strings"
)

// FakeProvider is a deterministic Provider for development and tests. It
// "verifies" any document whose number is not all zeroes, and rejects an
// all-zero number so the failure path is easy to exercise.
type FakeProvider struct{}

// Name identifies the provider in the audit trail.
func (FakeProvider) Name() string { return "fake" }

// Verify implements Provider.
func (FakeProvider) Verify(_ context.Context, req VerifyRequest) (VerifyResult, error) {
	if strings.Trim(req.IDNumber, "0") == "" {
		return VerifyResult{Verified: false, Reason: "identity could not be verified"}, nil
	}
	return VerifyResult{Verified: true, ProviderRef: "fake_" + last4(req.IDNumber)}, nil
}
