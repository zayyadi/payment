package approvals

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func transferReq() Request {
	return Request{UserID: "usr_a", DeviceID: "dev_a", Action: ActionTransfer, IdempotencyKey: "idem-key-1",
		Amount: 750000, RecipientUserID: "usr_b", RecipientHandle: "bola"}
}

func TestMessageIsTheAgreedLayout(t *testing.T) {
	msg, err := buildMessage("apc_1", "n0nce", transferReq())
	require.NoError(t, err)
	// The app parses these lines by position: changing them is a contract change.
	assert.Equal(t, strings.Join([]string{
		"approve/v1", "apc_1", "n0nce", "TRANSFER", "usr_a", "dev_a", "idem-key-1",
		"750000", "NGN", "0", "750000", "usr_b", "@bola", "@bola",
	}, "\n"), msg)

	key := Request{UserID: "usr_a", DeviceID: "dev_a", Action: ActionApprovalKey, IdempotencyKey: "idem-key-1", KeyFingerprint: "abc123"}
	msg, err = buildMessage("apc_1", "n0nce", key)
	require.NoError(t, err)
	assert.Contains(t, msg, "\nabc123\n", "the new key's fingerprint is part of what is signed")
}

func TestMessageRefusesInjectedLines(t *testing.T) {
	for _, bad := range []string{"bola\n1", "bo\rla", "bo\u202ela", "bo\x00la"} {
		r := transferReq()
		r.RecipientHandle = bad
		_, err := buildMessage("apc_1", "n", r)
		assert.ErrorIs(t, err, ErrInvalidRequest, "%q", bad)
	}
}

func TestHashBindsEveryMoneyField(t *testing.T) {
	base := transferReq().Hash()
	for name, change := range map[string]func(*Request){
		"amount":    func(r *Request) { r.Amount++ },
		"recipient": func(r *Request) { r.RecipientUserID = "usr_c" },
		"action":    func(r *Request) { r.Action = ActionPINChange },
	} {
		r := transferReq()
		change(&r)
		assert.NotEqual(t, base, r.Hash(), name)
	}
	r := transferReq()
	r.RecipientHandle = "renamed"
	assert.Equal(t, base, r.Hash(), "the recipient is bound by user id, not by handle")
}

func TestValidatePIN(t *testing.T) {
	const phone = "+2348031592604"
	for _, weak := range []string{"", "12345", "1234567", "12a456", "000000", "777777", "123456", "654321", "012345", "987654", "592604", "１２３９５１"} {
		assert.ErrorIs(t, validatePIN(weak, phone), ErrWeakPIN, "%q", weak)
	}
	for _, ok := range []string{"194726", "112233", "890123"} {
		assert.NoError(t, validatePIN(ok, phone), "%q", ok)
	}
}

func TestMethodsOffered(t *testing.T) {
	withKey := credentials{approvalKey: "k", pinSet: true}
	pinOnly := credentials{pinSet: true}
	assert.Equal(t, []string{MethodBiometric}, withKey.methods(ActionTransfer), "PIN is never a free alternative")
	assert.Equal(t, []string{MethodPIN}, pinOnly.methods(ActionTransfer))
	assert.Equal(t, []string{MethodPIN}, withKey.methods(ActionApprovalKey), "replacing the key needs the PIN")
	assert.Empty(t, credentials{}.methods(ActionTransfer))
}
