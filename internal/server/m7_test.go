package server

import (
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
)

// TestCreatePollInPickedSpace: the creation form names the spaces the
// account belongs to; the poll lands in the one picked, never in a
// space the creator is not a member of.
func TestCreatePollInPickedSpace(t *testing.T) {
	ts, mailer := newTestServer(t)
	owner := jarClient(t)
	signInByEmail(t, ts, mailer, owner, "owner@example.com")
	team := strings.TrimPrefix(createSpace(t, ts, owner, "Team"), "/spaces/")

	_, body := cGet(t, owner, ts.URL+"/")
	if !strings.Contains(body, `name="space"`) || !strings.Contains(body, `value="`+team+`" selected`) {
		t.Fatalf("creation form does not offer the current space preselected")
	}
	if !strings.Contains(body, "(personal)") {
		t.Errorf("personal space not labelled as such")
	}

	stranger := jarClient(t)
	signInByEmail(t, ts, mailer, stranger, "stranger@example.com")
	form := url.Values{"title": {"Sneaky"}, "kind": {"allday"}, "option_date": {"2026-10-01"}, "space": {team}}
	if resp, _ := cPost(t, stranger, ts.URL+"/polls", form); resp.StatusCode == http.StatusOK {
		t.Errorf("non-member created a poll in the space: %d", resp.StatusCode)
	}

	// Pick the personal space while Team is the current one.
	m := regexp.MustCompile(`name="space"[^>]*>\s*<option value="([a-z0-9]+)">`).FindStringSubmatch(body)
	if m == nil {
		t.Fatalf("no personal space in the picker")
	}
	form.Set("title", "Picked")
	form.Set("space", m[1])
	if resp, _ := cPost(t, owner, ts.URL+"/polls", form); resp.StatusCode != http.StatusOK {
		t.Fatalf("create in picked space: %d", resp.StatusCode)
	}
	// The personal space is not the current one: its group (headed by
	// its name) only shows when it holds the poll.
	_, body = cGet(t, owner, ts.URL+"/dashboard")
	if !strings.Contains(body, "Picked") || !strings.Contains(body, `font-semibold">owner</h3>`) {
		t.Errorf("poll did not land in the picked space")
	}
	if strings.Contains(body, "Sneaky") {
		t.Errorf("stranger's poll listed")
	}
}

// TestMovePollBetweenSpaces: an organizer moves a claimed poll into
// another space they belong to; a space they are not in is refused,
// and the admins of the new space can manage it.
func TestMovePollBetweenSpaces(t *testing.T) {
	ts, mailer := newTestServer(t)
	owner := jarClient(t)
	signInByEmail(t, ts, mailer, owner, "owner@example.com")

	// A poll in the personal space (the current one at first).
	resp, _ := cPost(t, owner, ts.URL+"/polls", url.Values{"title": {"Offsite"}, "kind": {"allday"}, "option_date": {"2026-10-01"}})
	if resp.StatusCode != http.StatusOK || !strings.HasSuffix(resp.Request.URL.Path, "/manage") {
		t.Fatalf("create: %d at %s", resp.StatusCode, resp.Request.URL.Path)
	}
	manage := resp.Request.URL.Path
	team := strings.TrimPrefix(createSpace(t, ts, owner, "Team"), "/spaces/")

	// Someone else's space is out of reach.
	other := jarClient(t)
	signInByEmail(t, ts, mailer, other, "other@example.com")
	elsewhere := strings.TrimPrefix(createSpace(t, ts, other, "Elsewhere"), "/spaces/")
	if resp, _ := cPostS(t, ts, owner, manage+"/move", url.Values{"space": {elsewhere}}); resp.StatusCode == http.StatusOK {
		t.Errorf("moved into a space the organizer is not in: %d", resp.StatusCode)
	}
	// Nor can a stranger move the poll.
	if resp, _ := cPostS(t, ts, other, manage+"/move", url.Values{"space": {elsewhere}}); resp.StatusCode != http.StatusForbidden {
		t.Errorf("stranger moved the poll: %d", resp.StatusCode)
	}

	_, body := cGet(t, owner, ts.URL+manage)
	if !strings.Contains(body, manage+"/move") || !strings.Contains(body, `<option value="`+team+`">`) {
		t.Fatalf("admin page offers no move to Team")
	}
	resp, body = cPostS(t, ts, owner, manage+"/move", url.Values{"space": {team}})
	if resp.StatusCode != http.StatusOK || resp.Request.URL.Path != manage || !strings.Contains(body, "now lives in Team") {
		t.Fatalf("move: %d at %s", resp.StatusCode, resp.Request.URL.Path)
	}

	// A Team admin now manages it.
	cPostS(t, ts, owner, "/spaces/"+team+"/invitations", url.Values{"email": {"admin@example.com"}, "role": {"admin"}})
	_, mailBody := mailer.last(t)
	m := inviteLinkRe.FindStringSubmatch(mailBody)
	if m == nil {
		t.Fatal("no invitation link")
	}
	admin := jarClient(t)
	signInByEmail(t, ts, mailer, admin, "admin@example.com")
	cPostS(t, ts, admin, "/invitations/"+m[1], nil)
	if resp, _ := cGet(t, admin, ts.URL+manage); resp.StatusCode != http.StatusOK {
		t.Errorf("Team admin cannot manage the moved poll: %d", resp.StatusCode)
	}
}

// TestOrganizerEditsParticipant: the organizer corrects a participant's
// answers; the grid shows the new row, the participant is emailed when
// the organizer asks, and a row of another poll is out of reach.
func TestOrganizerEditsParticipant(t *testing.T) {
	ts, mailer := newTestServer(t)
	adminPath := createPoll(t, ts, nil)
	_, body := get(t, ts, pollPath(adminPath), nil)
	opts := optionIDs(t, body)
	resp, _ := postForm(t, ts, pollPath(adminPath)+"/participants", url.Values{
		"name": {"Bob"}, "email": {"bob@example.com"}, "vote_" + opts[0]: {"yes"}, "vote_" + opts[1]: {"yes"},
	})
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("vote: %d", resp.StatusCode)
	}

	_, body = get(t, ts, adminPath, nil)
	m := regexp.MustCompile(`href="(` + regexp.QuoteMeta(adminPath) + `/participants/\d+)"`).FindStringSubmatch(body)
	if m == nil {
		t.Fatalf("no edit link on the admin page")
	}
	editPath := m[1]
	resp, body = get(t, ts, editPath, nil)
	if resp.StatusCode != http.StatusOK || !strings.Contains(body, `name="notify"`) || !strings.Contains(body, `value="yes" checked`) {
		t.Fatalf("edit page: %d, notify offered %v", resp.StatusCode, strings.Contains(body, `name="notify"`))
	}

	// An empty ballot is refused in place, the typed name kept.
	resp, body = postForm(t, ts, editPath, url.Values{"name": {"Robert"}})
	if resp.StatusCode != http.StatusUnprocessableEntity || !strings.Contains(body, `value="Robert"`) {
		t.Errorf("empty ballot: %d", resp.StatusCode)
	}

	sent := mailer.count()
	resp, body = postForm(t, ts, editPath, url.Values{
		"name": {"Robert"}, "vote_" + opts[0]: {"no"}, "vote_" + opts[1]: {"ifneedbe"}, "notify": {"1"},
	})
	if resp.StatusCode != http.StatusOK || resp.Request.URL.Path != adminPath || !strings.Contains(body, "got an email") {
		t.Fatalf("save: %d at %s", resp.StatusCode, resp.Request.URL.Path)
	}
	if mailer.count() != sent+1 {
		t.Fatalf("participant not emailed")
	}
	to, text := mailer.last(t)
	if to != "bob@example.com" || !strings.Contains(text, "— No\n") || !strings.Contains(text, "— If need be") || !strings.Contains(text, "Times in Europe/Paris") {
		t.Errorf("answers email to %s:\n%s", to, text)
	}
	_, body = get(t, ts, pollPath(adminPath), nil)
	if !strings.Contains(body, "Robert") || strings.Contains(body, ">Bob<") {
		t.Errorf("grid does not show the corrected row")
	}

	// Without notify, no email.
	sent = mailer.count()
	postForm(t, ts, editPath, url.Values{"name": {"Robert"}, "vote_" + opts[0]: {"yes"}})
	if mailer.count() != sent {
		t.Errorf("emailed without being asked")
	}

	// The row is not reachable through another poll's admin link.
	other := createPoll(t, ts, nil)
	id := editPath[strings.LastIndex(editPath, "/"):]
	if resp, _ := get(t, ts, other+"/participants"+id, nil); resp.StatusCode != http.StatusNotFound {
		t.Errorf("foreign participant: %d, want 404", resp.StatusCode)
	}
	if resp, _ := postForm(t, ts, other+"/participants"+id, url.Values{"name": {"X"}, "vote_" + opts[0]: {"no"}}); resp.StatusCode != http.StatusNotFound {
		t.Errorf("foreign participant edit: %d, want 404", resp.StatusCode)
	}
}
