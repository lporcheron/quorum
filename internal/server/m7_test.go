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
