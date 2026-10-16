package server

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
)

var (
	inviteLinkRe = regexp.MustCompile(`/invitations/([1-9A-HJ-NP-Za-km-z]{26})`)
	transferRe   = regexp.MustCompile(`/members/(\d+)/transfer`)
)

// createSpace makes a space through the dashboard form and returns its
// settings path (found in the redirected dashboard).
func createSpace(t *testing.T, ts *httptest.Server, c *http.Client, name string) string {
	t.Helper()
	resp, body := cPostS(t, ts, c, "/spaces", url.Values{"name": {name}})
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, name) {
		t.Fatalf("create space: %d", resp.StatusCode)
	}
	m := regexp.MustCompile(`/spaces/([a-z0-9]+)/settings`).FindStringSubmatch(body)
	if m == nil {
		t.Fatalf("no settings link on dashboard:\n%s", body)
	}
	return "/spaces/" + m[1]
}

func TestSpaceLifecycle(t *testing.T) {
	ts, mailer := newTestServer(t)

	owner := jarClient(t)
	signInByEmail(t, ts, mailer, owner, "owner@example.com")
	spacePath := createSpace(t, ts, owner, "Bleemeo")

	// Settings: rename, default tz, retention.
	resp, body := cPostS(t, ts, owner, spacePath+"/settings", url.Values{
		"name":             {"Bleemeo Team"},
		"default_timezone": {"Europe/Paris"},
		"retention_days":   {"30"},
	})
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, "Bleemeo Team") || !strings.Contains(body, `value="30"`) {
		t.Fatalf("settings update: %d", resp.StatusCode)
	}

	// Invite a member: the test mailer is enabled, so the link travels
	// by email.
	resp, body = cPostS(t, ts, owner, spacePath+"/invitations", url.Values{
		"email": {"member@example.com"}, "role": {"member"},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("invite: %d", resp.StatusCode)
	}
	if !strings.Contains(body, "member@example.com") {
		t.Errorf("pending invitation not listed")
	}
	_, mailBody := mailer.last(t)
	m := inviteLinkRe.FindStringSubmatch(mailBody)
	if m == nil {
		t.Fatalf("no invitation link in mail:\n%s", mailBody)
	}
	invitePath := "/invitations/" + m[1]

	// The invitee signs in and accepts.
	member := jarClient(t)
	signInByEmail(t, ts, mailer, member, "member@example.com")
	resp, body = cGet(t, member, ts.URL+invitePath)
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, "Bleemeo Team") {
		t.Fatalf("invitation page: %d", resp.StatusCode)
	}
	resp, body = cPostS(t, ts, member, invitePath, nil)
	if resp.StatusCode != http.StatusOK || resp.Request.URL.Path != "/dashboard" {
		t.Fatalf("accept: %d at %s", resp.StatusCode, resp.Request.URL.Path)
	}
	if !strings.Contains(body, "Bleemeo Team") {
		t.Errorf("dashboard not switched to the joined space")
	}
	// A member gets the members page, without the admin controls, and
	// can leave.
	if strings.Contains(body, "Space settings") {
		t.Errorf("member sees the settings link")
	}
	resp, body = cGet(t, member, ts.URL+spacePath+"/settings")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("member opened the space page: %d", resp.StatusCode)
	}
	for _, admin := range []string{spacePath + "/invitations", `name="retention_days"`, "owner@example.com"} {
		if strings.Contains(body, admin) {
			t.Errorf("member sees admin-only %q", admin)
		}
	}
	if !strings.Contains(body, spacePath+"/leave") {
		t.Errorf("member has no way to leave")
	}

	// The invitation is single use.
	resp, _ = cGet(t, member, ts.URL+invitePath)
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("consumed invitation still resolves: %d", resp.StatusCode)
	}
	// Leaving takes the member out; the space page closes behind them.
	resp, _ = cPostS(t, ts, member, spacePath+"/leave", nil)
	if resp.Request.URL.Path != "/dashboard" {
		t.Errorf("leave landed on %s", resp.Request.URL.Path)
	}
	if resp, _ = cGet(t, member, ts.URL+spacePath+"/settings"); resp.StatusCode != http.StatusForbidden {
		t.Errorf("former member opened the space page: %d", resp.StatusCode)
	}
}

func TestSpacePollAuthorization(t *testing.T) {
	ts, mailer := newTestServer(t)

	// Owner creates the space; admin and member join it.
	owner := jarClient(t)
	signInByEmail(t, ts, mailer, owner, "owner@example.com")
	spacePath := createSpace(t, ts, owner, "Team")

	join := func(email, role string) *http.Client {
		if _, body := cPostS(t, ts, owner, spacePath+"/invitations", url.Values{
			"email": {email}, "role": {role},
		}); body == "" {
			t.Fatal("invite failed")
		}
		_, mailBody := mailer.last(t)
		m := inviteLinkRe.FindStringSubmatch(mailBody)
		if m == nil {
			t.Fatalf("no invite link for %s", email)
		}
		c := jarClient(t)
		signInByEmail(t, ts, mailer, c, email)
		if resp, _ := cPostS(t, ts, c, "/invitations/"+m[1], nil); resp.StatusCode != http.StatusOK {
			t.Fatalf("accept for %s: %d", email, resp.StatusCode)
		}
		return c
	}
	admin := join("admin@example.com", "admin")
	member := join("member@example.com", "member")

	// The member creates a poll: it lands in the current space with the
	// space retention, no claim needed.
	resp, _ := cPost(t, member, ts.URL+"/polls", url.Values{
		"title":       {"Member poll"},
		"kind":        {"allday"},
		"option_date": {"2026-10-01"},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("member create poll: %d", resp.StatusCode)
	}
	// Signed-in creators land on /manage, no capability token needed.
	if !strings.HasSuffix(resp.Request.URL.Path, "/manage") {
		t.Fatalf("signed-in creation landed on %s, want .../manage", resp.Request.URL.Path)
	}
	pollPublic := strings.TrimSuffix(resp.Request.URL.Path, "/manage")

	// The space admin manages the member's poll through /manage.
	resp, _ = cGet(t, admin, ts.URL+pollPublic+"/manage")
	if resp.StatusCode != http.StatusOK {
		t.Errorf("space admin manage: %d, want 200", resp.StatusCode)
	}
	// The owner too.
	resp, _ = cGet(t, owner, ts.URL+pollPublic+"/manage")
	if resp.StatusCode != http.StatusOK {
		t.Errorf("space owner manage: %d, want 200", resp.StatusCode)
	}

	// Another member manages only their own polls.
	other := join("other@example.com", "member")
	resp, _ = cGet(t, other, ts.URL+pollPublic+"/manage")
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("plain member managed someone else's poll: %d, want 403", resp.StatusCode)
	}

	// The member's own dashboard shows the manage link for their poll.
	_, body := cGet(t, member, ts.URL+"/dashboard")
	if !strings.Contains(body, pollPublic+"/manage") {
		t.Errorf("member dashboard missing manage link for own poll")
	}
	// The admin's dashboard shows it too (manageable by role).
	_, body = cGet(t, admin, ts.URL+"/dashboard")
	if !strings.Contains(body, pollPublic+"/manage") || !strings.Contains(body, "Member poll") {
		t.Errorf("admin dashboard missing the member's poll")
	}
}

func TestSpaceRetentionAppliesToPolls(t *testing.T) {
	ts, mailer := newTestServer(t)
	owner := jarClient(t)
	signInByEmail(t, ts, mailer, owner, "owner@example.com")
	spacePath := createSpace(t, ts, owner, "Short")
	if resp, _ := cPostS(t, ts, owner, spacePath+"/settings", url.Values{
		"name": {"Short"}, "default_timezone": {""}, "retention_days": {"7"},
	}); resp.StatusCode != http.StatusOK {
		t.Fatal("settings")
	}

	// Poll created in this space inherits the 7-day horizon: vote on it
	// 1 day later and it still expires 7 days after the vote, not 180.
	// (Here we just check creation worked; the horizon math is covered
	// by domain tests.)
	resp, _ := cPost(t, owner, ts.URL+"/polls", url.Values{
		"title": {"Quick"}, "kind": {"allday"}, "option_date": {"2026-10-01"},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("create: %d", resp.StatusCode)
	}
}

func TestTransferOwnershipFlow(t *testing.T) {
	ts, mailer := newTestServer(t)
	owner := jarClient(t)
	signInByEmail(t, ts, mailer, owner, "owner@example.com")
	spacePath := createSpace(t, ts, owner, "Handover")

	// Bring in an admin.
	cPostS(t, ts, owner, spacePath+"/invitations", url.Values{"email": {"heir@example.com"}, "role": {"admin"}})
	_, mailBody := mailer.last(t)
	m := inviteLinkRe.FindStringSubmatch(mailBody)
	heir := jarClient(t)
	signInByEmail(t, ts, mailer, heir, "heir@example.com")
	cPostS(t, ts, heir, "/invitations/"+m[1], nil)

	// Find the heir's user id on the settings page (transfer form).
	_, body := cGet(t, owner, ts.URL+spacePath+"/settings")
	tm := transferRe.FindStringSubmatch(body)
	if tm == nil {
		t.Fatalf("no transfer form on settings page")
	}
	resp, _ := cPostS(t, ts, owner, spacePath+"/members/"+tm[1]+"/transfer", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("transfer: %d", resp.StatusCode)
	}
	// The previous owner is now an admin: the page shows a transfer
	// action against them (the heir is owner and sees it).
	_, body = cGet(t, heir, ts.URL+spacePath+"/settings")
	if !strings.Contains(body, "/transfer") {
		t.Errorf("heir does not see owner controls after transfer")
	}
	// The previous owner no longer has owner controls over roles.
	resp, _ = cPostS(t, ts, owner, spacePath+"/members/"+tm[1]+"/role", url.Values{"role": {"member"}})
	if resp.StatusCode != http.StatusForbidden && resp.StatusCode != http.StatusConflict {
		t.Errorf("previous owner still changes roles: %d", resp.StatusCode)
	}
}

// TestDashboardListsEverySpace covers the all-spaces dashboard: a poll
// in a shared space stays visible from the personal space, and space
// access control still applies — a stranger's dashboard never lists it.
func TestDashboardListsEverySpace(t *testing.T) {
	ts, mailer := newTestServer(t)

	owner := jarClient(t)
	signInByEmail(t, ts, mailer, owner, "owner@example.com")
	createSpace(t, ts, owner, "Team") // switches to it

	resp, _ := cPost(t, owner, ts.URL+"/polls", url.Values{
		"title":       {"Team offsite"},
		"kind":        {"allday"},
		"option_date": {"2026-10-01"},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("create poll: %d", resp.StatusCode)
	}
	pollPublic := strings.TrimSuffix(resp.Request.URL.Path, "/manage")

	// Back to the personal space: the only unselected switcher option.
	_, body := cGet(t, owner, ts.URL+"/dashboard")
	m := regexp.MustCompile(`<option value="([a-z0-9]+)">`).FindStringSubmatch(body)
	if m == nil {
		t.Fatalf("no other space in the switcher:\n%s", body)
	}
	resp, body = cPostS(t, ts, owner, "/spaces/switch", url.Values{"slug": {m[1]}})
	if resp.StatusCode != http.StatusOK || resp.Request.URL.Path != "/dashboard" {
		t.Fatalf("switch: %d at %s", resp.StatusCode, resp.Request.URL.Path)
	}
	if !strings.Contains(body, "Team offsite") || !strings.Contains(body, pollPublic+"/manage") {
		t.Errorf("personal-space dashboard hides the shared space's poll")
	}

	stranger := jarClient(t)
	signInByEmail(t, ts, mailer, stranger, "stranger@example.com")
	if _, body := cGet(t, stranger, ts.URL+"/dashboard"); strings.Contains(body, "Team offsite") {
		t.Errorf("stranger's dashboard lists a poll from a space they are not in")
	}
}

// TestSpaceDefaultTimezoneSeedsTheForm: a space's default zone is the
// one the creation form starts on, and the script is told to keep it.
func TestSpaceDefaultTimezoneSeedsTheForm(t *testing.T) {
	ts, mailer := newTestServer(t)
	owner := jarClient(t)
	signInByEmail(t, ts, mailer, owner, "owner@example.com")
	spacePath := createSpace(t, ts, owner, "Tokyo office")
	if resp, _ := cPostS(t, ts, owner, spacePath+"/settings", url.Values{
		"name": {"Tokyo office"}, "default_timezone": {"Asia/Tokyo"}, "retention_days": {""},
	}); resp.StatusCode != http.StatusOK {
		t.Fatal("settings")
	}
	_, body := cGet(t, owner, ts.URL+"/")
	if !strings.Contains(body, `data-tz-fixed`) || !strings.Contains(body, `<option value="Asia/Tokyo" selected`) {
		t.Errorf("creation form does not start on the space zone")
	}
}

// TestRefusedSpaceFormsStayInPlace: a refused invitation or settings
// change comes back on the space page, message beside the form and
// input kept — not on a bare error page.
func TestRefusedSpaceFormsStayInPlace(t *testing.T) {
	ts, mailer := newTestServer(t)
	owner := jarClient(t)
	signInByEmail(t, ts, mailer, owner, "owner@example.com")
	spacePath := createSpace(t, ts, owner, "Crew")

	resp, body := cPostS(t, ts, owner, spacePath+"/invitations", url.Values{"email": {"owner@example.com"}, "role": {"admin"}})
	if resp.StatusCode != http.StatusConflict || !strings.Contains(body, `id="invite-error"`) ||
		!strings.Contains(body, `value="owner@example.com"`) || !strings.Contains(body, `<option value="admin" selected`) {
		t.Errorf("refused invitation: %d, form not re-rendered with input", resp.StatusCode)
	}

	resp, body = cPostS(t, ts, owner, spacePath+"/settings", url.Values{"name": {"Crew"}, "retention_days": {"99999"}})
	if resp.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, `id="settings-error"`) ||
		!strings.Contains(body, `value="99999"`) {
		t.Errorf("refused settings: %d, form not re-rendered with input", resp.StatusCode)
	}
}
