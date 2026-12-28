package identity

import (
	"context"
	"errors"
	"testing"
	"time"
)

func newService() *Service { return NewService(NewMemoryStore()) }

func mustRegister(t *testing.T, svc *Service, in RegisterInput) (*User, string) {
	t.Helper()
	u, token, err := svc.Register(context.Background(), in)
	if err != nil {
		t.Fatalf("register %s: %v", in.Handle, err)
	}
	return u, token
}

func TestRegisterIssuesResolvableSession(t *testing.T) {
	svc := newService()
	ctx := context.Background()

	u, token := mustRegister(t, svc, RegisterInput{
		Handle: "@Ada", Email: "Ada@Example.com", Phone: "+234 801 234 5678", Password: "s3cret-pass",
	})
	if u.Handle != "ada" {
		t.Errorf("handle = %q, want normalised %q", u.Handle, "ada")
	}
	if u.Email != "ada@example.com" {
		t.Errorf("email = %q, want normalised %q", u.Email, "ada@example.com")
	}
	if u.KYCStatus != "PENDING" || u.KYCTier != 0 {
		t.Errorf("kyc = (%d, %s), want (0, PENDING)", u.KYCTier, u.KYCStatus)
	}
	if u.PasswordHash == "" || u.PasswordHash == "s3cret-pass" {
		t.Errorf("password hash not stored correctly: %q", u.PasswordHash)
	}
	if token == "" {
		t.Fatal("expected a session token")
	}

	got, err := svc.ResolveSession(ctx, token)
	if err != nil {
		t.Fatalf("resolve session: %v", err)
	}
	if got.ID != u.ID {
		t.Errorf("resolved user %s, want %s", got.ID, u.ID)
	}
}

func TestRegisterRejectsDuplicates(t *testing.T) {
	svc := newService()
	ctx := context.Background()
	mustRegister(t, svc, RegisterInput{Handle: "ada", Email: "ada@example.com", Phone: "+2348010000001", Password: "password1"})

	cases := []struct {
		name string
		in   RegisterInput
		want error
	}{
		{"handle", RegisterInput{Handle: "ada", Email: "other@example.com", Phone: "+2348010000002", Password: "password1"}, ErrHandleTaken},
		{"email", RegisterInput{Handle: "ada2", Email: "ada@example.com", Phone: "+2348010000003", Password: "password1"}, ErrEmailTaken},
		{"phone", RegisterInput{Handle: "ada3", Email: "ada3@example.com", Phone: "+2348010000001", Password: "password1"}, ErrPhoneTaken},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, _, err := svc.Register(ctx, tc.in); !errors.Is(err, tc.want) {
				t.Errorf("err = %v, want %v", err, tc.want)
			}
		})
	}
}

func TestRegisterValidatesInput(t *testing.T) {
	svc := newService()
	ctx := context.Background()
	cases := []struct {
		name  string
		in    RegisterInput
		field string
	}{
		{"short handle", RegisterInput{Handle: "ab", Email: "a@b.com", Phone: "+2348010000001", Password: "password1"}, "handle"},
		{"bad email", RegisterInput{Handle: "ada", Email: "nope", Phone: "+2348010000001", Password: "password1"}, "email"},
		{"bad phone", RegisterInput{Handle: "ada", Email: "a@b.com", Phone: "call-me", Password: "password1"}, "phone"},
		{"short password", RegisterInput{Handle: "ada", Email: "a@b.com", Phone: "+2348010000001", Password: "short"}, "password"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := svc.Register(ctx, tc.in)
			var ve ValidationError
			if !errors.As(err, &ve) {
				t.Fatalf("err = %v, want ValidationError", err)
			}
			if ve.Field != tc.field {
				t.Errorf("field = %q, want %q", ve.Field, tc.field)
			}
		})
	}
}

func TestLoginByIdentifier(t *testing.T) {
	svc := newService()
	ctx := context.Background()
	u, _ := mustRegister(t, svc, RegisterInput{Handle: "ada", Email: "ada@example.com", Phone: "+2348010000001", Password: "password1"})

	for _, identifier := range []string{"ada@example.com", "ada", "@ada", "+2348010000001"} {
		got, token, err := svc.Login(ctx, identifier, "password1")
		if err != nil {
			t.Errorf("login by %q: %v", identifier, err)
			continue
		}
		if got.ID != u.ID || token == "" {
			t.Errorf("login by %q returned user %s token %q", identifier, got.ID, token)
		}
	}
}

func TestLoginRejectsBadCredentials(t *testing.T) {
	svc := newService()
	ctx := context.Background()
	mustRegister(t, svc, RegisterInput{Handle: "ada", Email: "ada@example.com", Phone: "+2348010000001", Password: "password1"})

	if _, _, err := svc.Login(ctx, "ada@example.com", "wrong"); !errors.Is(err, ErrInvalidCredentials) {
		t.Errorf("wrong password = %v, want ErrInvalidCredentials", err)
	}
	if _, _, err := svc.Login(ctx, "ghost@example.com", "password1"); !errors.Is(err, ErrInvalidCredentials) {
		t.Errorf("unknown user = %v, want ErrInvalidCredentials", err)
	}
}

func TestResolveHandle(t *testing.T) {
	svc := newService()
	ctx := context.Background()
	u, _ := mustRegister(t, svc, RegisterInput{Handle: "ada", Email: "ada@example.com", Phone: "+2348010000001", Password: "password1"})

	for _, h := range []string{"ada", "@Ada", " ADA "} {
		id, err := svc.ResolveHandle(ctx, h)
		if err != nil || id != u.ID {
			t.Errorf("resolve %q = (%q, %v), want (%q, nil)", h, id, err, u.ID)
		}
	}
	if _, err := svc.ResolveHandle(ctx, "ghost"); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown handle = %v, want ErrNotFound", err)
	}
}

func TestSessionExpires(t *testing.T) {
	store := NewMemoryStore()
	now := time.Now()
	svc := NewService(store, WithClock(func() time.Time { return now }), WithSessionTTL(time.Hour))
	ctx := context.Background()
	_, token := mustRegister(t, svc, RegisterInput{Handle: "ada", Email: "ada@example.com", Phone: "+2348010000001", Password: "password1"})

	if _, err := svc.ResolveSession(ctx, token); err != nil {
		t.Fatalf("resolve fresh session: %v", err)
	}
	now = now.Add(2 * time.Hour)
	if _, err := svc.ResolveSession(ctx, token); !errors.Is(err, ErrSessionInvalid) {
		t.Errorf("expired session = %v, want ErrSessionInvalid", err)
	}
}

func TestLogoutRevokesSession(t *testing.T) {
	svc := newService()
	ctx := context.Background()
	_, token := mustRegister(t, svc, RegisterInput{Handle: "ada", Email: "ada@example.com", Phone: "+2348010000001", Password: "password1"})

	if err := svc.Logout(ctx, token); err != nil {
		t.Fatalf("logout: %v", err)
	}
	if _, err := svc.ResolveSession(ctx, token); !errors.Is(err, ErrSessionInvalid) {
		t.Errorf("revoked session = %v, want ErrSessionInvalid", err)
	}
}

func TestResolveSessionRejectsUnknownToken(t *testing.T) {
	svc := newService()
	if _, err := svc.ResolveSession(context.Background(), "deadbeef"); !errors.Is(err, ErrSessionInvalid) {
		t.Errorf("unknown token = %v, want ErrSessionInvalid", err)
	}
}
