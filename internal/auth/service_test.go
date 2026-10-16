package auth

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/lporcheron/quorum/internal/store/storetest"
)

var testNow = time.Date(2026, time.July, 29, 10, 0, 0, 0, time.UTC)

func newTestService(t *testing.T, open bool, domains []string) (context.Context, *Service) {
	return newTestServiceVar(t, &open, domains)
}

func newTestServiceVar(t *testing.T, open *bool, domains []string) (context.Context, *Service) {
	t.Helper()
	ctx := context.Background()
	_, st := storetest.Open(t)
	return ctx, NewService(st, func() time.Time { return testNow }, Policy{
		RegistrationsOpen: func(context.Context) bool { return *open },
		AllowedDomains:    domains,
	})
}

func google(sub, email string) Login {
	return Login{Provider: "google", Subject: sub, Email: email, EmailVerified: true, Name: "Alice Google"}
}

func TestFirstSignInCreatesAccountAndPersonalSpace(t *testing.T) {
	ctx, s := newTestService(t, true, nil)
	u, err := s.Complete(ctx, google("g-1", "alice@example.com"), Defaults{Locale: "fr", Timezone: "Europe/Paris"})
	if err != nil {
		t.Fatalf("Complete: %v", err)
	}
	if u.Email != "alice@example.com" || u.Name != "Alice Google" || u.Locale != "fr" || u.Timezone != "Europe/Paris" {
		t.Errorf("user = %+v", u)
	}
	if u.PersonalSpaceID == 0 {
		t.Error("personal space not created")
	}

	// Same identity again → same user, no duplicate.
	again, err := s.Complete(ctx, google("g-1", "alice@example.com"), Defaults{})
	if err != nil || again.ID != u.ID {
		t.Errorf("returning sign-in: %v (id %d vs %d)", err, again.ID, u.ID)
	}
}

func TestMergeOnVerifiedEmailOnly(t *testing.T) {
	ctx, s := newTestService(t, true, nil)
	u, err := s.Complete(ctx, google("g-1", "alice@example.com"), Defaults{})
	if err != nil {
		t.Fatalf("Complete: %v", err)
	}

	// Same verified email through another provider → same account.
	merged, err := s.Complete(ctx, Login{
		Provider: "oidc", Subject: "corp-77", Email: "Alice@Example.com", EmailVerified: true, Name: "Alice Corp",
	}, Defaults{})
	if err != nil {
		t.Fatalf("merge: %v", err)
	}
	if merged.ID != u.ID {
		t.Errorf("verified-email merge failed: %d vs %d", merged.ID, u.ID)
	}

	// The attacker's classic: same email, NOT verified → refused, and
	// no ghost account either.
	_, err = s.Complete(ctx, Login{
		Provider: "oidc", Subject: "evil-1", Email: "alice@example.com", EmailVerified: false,
	}, Defaults{})
	if !errors.Is(err, ErrEmailUnverified) {
		t.Errorf("unverified merge: err = %v, want ErrEmailUnverified", err)
	}

	// No email at all → refused too.
	_, err = s.Complete(ctx, Login{Provider: "oidc", Subject: "evil-2"}, Defaults{})
	if !errors.Is(err, ErrEmailUnverified) {
		t.Errorf("missing email: err = %v", err)
	}

	// But the already-attached identity keeps signing in even though it
	// was registered before: rule 1 beats rule 2.
	back, err := s.Complete(ctx, Login{Provider: "oidc", Subject: "corp-77", EmailVerified: false}, Defaults{})
	if err != nil || back.ID != u.ID {
		t.Errorf("existing identity sign-in: %v", err)
	}
}

func TestRegistrationGates(t *testing.T) {
	ctx, s := newTestService(t, false, nil)
	_, err := s.Complete(ctx, google("g-9", "new@example.com"), Defaults{})
	if !errors.Is(err, ErrRegistrationsClosed) {
		t.Errorf("closed registrations: err = %v", err)
	}

	ctx, s = newTestService(t, true, []string{"bleemeo.com"})
	if _, err := s.Complete(ctx, google("g-1", "lionel@bleemeo.com"), Defaults{}); err != nil {
		t.Errorf("allowed domain rejected: %v", err)
	}
	if _, err := s.Complete(ctx, google("g-2", "someone@gmail.com"), Defaults{}); !errors.Is(err, ErrEmailNotAllowed) {
		t.Errorf("blocked domain accepted: %v", err)
	}

	// Closed registrations never lock out existing users.
	openFlag := true
	ctx2, closed := newTestServiceVar(t, &openFlag, nil)
	if _, err := closed.Complete(ctx2, google("g-5", "old@example.com"), Defaults{}); err != nil {
		t.Fatalf("seed user: %v", err)
	}
	openFlag = false
	if _, err := closed.Complete(ctx2, google("g-5", "old@example.com"), Defaults{}); err != nil {
		t.Errorf("existing user locked out: %v", err)
	}
}

func TestMagicLinkFlow(t *testing.T) {
	ctx, s := newTestService(t, true, nil)

	var sentTo, sentToken string
	send := func(email, token string) error { sentTo, sentToken = email, token; return nil }

	if err := s.RequestMagicLink(ctx, "Carol@Example.com", "/dashboard", send); err != nil {
		t.Fatalf("RequestMagicLink: %v", err)
	}
	if sentTo != "carol@example.com" || sentToken == "" {
		t.Fatalf("mail: to=%q token=%q", sentTo, sentToken)
	}

	u, redirect, err := s.ConsumeMagicLink(ctx, sentToken, Defaults{Locale: "fr"})
	if err != nil {
		t.Fatalf("ConsumeMagicLink: %v", err)
	}
	if u.Email != "carol@example.com" || redirect != "/dashboard" {
		t.Errorf("user %+v redirect %q", u, redirect)
	}

	// Single use.
	if _, _, err := s.ConsumeMagicLink(ctx, sentToken, Defaults{}); !errors.Is(err, ErrInvalidToken) {
		t.Errorf("token reuse: err = %v", err)
	}
	// Garbage token.
	if _, _, err := s.ConsumeMagicLink(ctx, "nope", Defaults{}); !errors.Is(err, ErrInvalidToken) {
		t.Errorf("garbage token: err = %v", err)
	}
}

func TestMagicLinkExpiry(t *testing.T) {
	ctx, s := newTestService(t, true, nil)
	var token string
	if err := s.RequestMagicLink(ctx, "dave@example.com", "", func(_, tok string) error { token = tok; return nil }); err != nil {
		t.Fatalf("RequestMagicLink: %v", err)
	}
	s.now = func() time.Time { return testNow.Add(16 * time.Minute) }
	if _, _, err := s.ConsumeMagicLink(ctx, token, Defaults{}); !errors.Is(err, ErrInvalidToken) {
		t.Errorf("expired token accepted: %v", err)
	}
}

func TestMagicLinkDoesNotLeakAccounts(t *testing.T) {
	// Registrations closed, unknown email: succeed silently, send nothing.
	ctx, s := newTestService(t, false, nil)
	sent := false
	err := s.RequestMagicLink(ctx, "stranger@example.com", "", func(_, _ string) error { sent = true; return nil })
	if err != nil || sent {
		t.Errorf("err=%v sent=%v, want silent no-op", err, sent)
	}

	// Evil redirects are stripped.
	ctx, s = newTestService(t, true, nil)
	var token string
	if err := s.RequestMagicLink(ctx, "eve@example.com", "https://evil.example", func(_, tok string) error { token = tok; return nil }); err != nil {
		t.Fatal(err)
	}
	_, redirect, err := s.ConsumeMagicLink(ctx, token, Defaults{})
	if err != nil || redirect != "" {
		t.Errorf("redirect = %q, want empty", redirect)
	}
}

// TestSignupProviders covers an SSO-only instance: only the listed
// providers create accounts, while an existing account still signs in
// through any provider (here a magic link) and admins keep their
// bootstrap exception.
func TestSignupProviders(t *testing.T) {
	ctx := context.Background()
	_, st := storetest.Open(t)
	s := NewService(st, func() time.Time { return testNow }, Policy{
		SignupProviders: []string{"oidc"},
		AdminEmails:     []string{"root@example.com"},
	})
	sso := func(sub, email string) Login {
		return Login{Provider: "oidc", Subject: sub, Email: email, EmailVerified: true}
	}

	if _, err := s.Complete(ctx, google("g-1", "alice@example.com"), Defaults{}); !errors.Is(err, ErrSignupProvider) {
		t.Errorf("google sign-up on an oidc-only instance: err = %v", err)
	}
	if _, err := s.Complete(ctx, sso("o-1", "alice@example.com"), Defaults{}); err != nil {
		t.Fatalf("oidc sign-up rejected: %v", err)
	}
	// Alice now exists: Google attaches through her verified email.
	if _, err := s.Complete(ctx, google("g-1", "alice@example.com"), Defaults{}); err != nil {
		t.Errorf("existing account blocked on another provider: %v", err)
	}

	// Magic links: no email for a stranger, a working link for Alice.
	sent := ""
	send := func(_, tok string) error { sent = tok; return nil }
	if err := s.RequestMagicLink(ctx, "stranger@example.com", "", send); err != nil || sent != "" {
		t.Errorf("magic link to a stranger: err=%v sent=%q, want silent no-op", err, sent)
	}
	if err := s.RequestMagicLink(ctx, "alice@example.com", "", send); err != nil || sent == "" {
		t.Fatalf("magic link to an existing account: err=%v sent=%q", err, sent)
	}
	if _, _, err := s.ConsumeMagicLink(ctx, sent, Defaults{}); err != nil {
		t.Errorf("existing account blocked on magic link: %v", err)
	}

	if _, err := s.Complete(ctx, google("g-root", "root@example.com"), Defaults{}); err != nil {
		t.Errorf("admin locked out by the provider gate: %v", err)
	}
}

// TestAdminEmailBootstrapsAClosedInstance covers the lockout an
// operator would otherwise hit by hardening the instance before
// signing in once: with registrations closed and a domain allowlist
// that misses them, the address in QUORUM_ADMIN_EMAILS is the only way
// anyone ever gets an account here again.
func TestAdminEmailBootstrapsAClosedInstance(t *testing.T) {
	ctx := context.Background()
	_, st := storetest.Open(t)
	s := NewService(st, func() time.Time { return testNow }, Policy{
		RegistrationsOpen: func(context.Context) bool { return false },
		AllowedDomains:    []string{"bleemeo.com"},
		// Two addresses so the magic-link case below exercises one that
		// has no account yet; case is normalized on the way in.
		AdminEmails: []string{"Root@Example.com", "second@example.com"},
	})

	admin, err := s.Complete(ctx, google("g-admin", "root@example.com"), Defaults{})
	if err != nil {
		t.Fatalf("admin locked out of their own instance: %v", err)
	}
	if admin.PersonalSpaceID == 0 {
		t.Errorf("admin registered without a personal space")
	}
	// The exception is that one list, not a hole in the gates.
	if _, err := s.Complete(ctx, google("g-x", "stranger@example.com"), Defaults{}); !errors.Is(err, ErrRegistrationsClosed) {
		t.Errorf("stranger registered on a closed instance: %v", err)
	}
	if _, err := s.Complete(ctx, google("g-y", "someone@gmail.com"), Defaults{}); !errors.Is(err, ErrRegistrationsClosed) {
		t.Errorf("off-domain stranger registered: %v", err)
	}

	// The magic-link path uses the same rule, so the admin can sign in
	// by email on an instance with no OAuth provider configured.
	var sent int
	send := func(string, string) error { sent++; return nil }
	if err := s.RequestMagicLink(ctx, "admin2@example.com", "", send); err != nil {
		t.Fatalf("RequestMagicLink: %v", err)
	}
	if sent != 0 {
		t.Errorf("magic link sent to a non-admin on a closed instance")
	}
	if err := s.RequestMagicLink(ctx, "second@example.com", "", send); err != nil {
		t.Fatalf("RequestMagicLink for the admin: %v", err)
	}
	if sent != 1 {
		t.Errorf("no magic link for the admin address, sent = %d", sent)
	}
}

// TestRenamedAccountKeepsItsName: a name chosen on the account page is
// not overwritten by the provider's at the next sign-in.
func TestRenamedAccountKeepsItsName(t *testing.T) {
	ctx, s := newTestService(t, true, nil)
	u, err := s.Complete(ctx, google("g-7", "alice@example.com"), Defaults{Locale: "en"})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateSettings(ctx, u.ID, "  ", "fr"); !errors.Is(err, ErrNameRequired) {
		t.Errorf("blank name: %v, want ErrNameRequired", err)
	}
	if err := s.UpdateSettings(ctx, u.ID, strings.Repeat("é", 101), "fr"); !errors.Is(err, ErrNameTooLong) {
		t.Errorf("101-character name: %v, want ErrNameTooLong", err)
	}
	if err := s.UpdateSettings(ctx, u.ID, "Alice", "xx"); !errors.Is(err, ErrBadLocale) {
		t.Errorf("unknown language: %v, want ErrBadLocale", err)
	}
	if err := s.UpdateSettings(ctx, u.ID, "Alice L.", "fr"); err != nil {
		t.Fatalf("UpdateSettings: %v", err)
	}
	again, err := s.Complete(ctx, google("g-7", "alice@example.com"), Defaults{})
	if err != nil {
		t.Fatal(err)
	}
	if again.Name != "Alice L." || again.Locale != "fr" {
		t.Errorf("after sign-in: name %q locale %q, want the account's own", again.Name, again.Locale)
	}
}
