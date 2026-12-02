package handler

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/lporcheron/quorum/internal/poll"
	"github.com/lporcheron/quorum/internal/space"
	"github.com/lporcheron/quorum/web/templates"
)

// adminContext authorizes an organizer route and returns the base path
// its forms post to. Two doors: the capability token
// (/polls/{id}/admin/{token}) or, for claimed polls, the signed-in
// owner (/polls/{id}/manage).
func (h *Handler) adminContext(w http.ResponseWriter, r *http.Request) (poll.Poll, string, bool) {
	pollID := r.PathValue("pollID")
	if token := r.PathValue("adminToken"); token != "" {
		p, err := h.polls.Admin(r.Context(), pollID, token)
		if err != nil {
			h.domainError(w, r, err)
			return poll.Poll{}, "", false
		}
		return p, "/polls/" + pollID + "/admin/" + token, true
	}

	base := "/polls/" + pollID + "/manage"
	user := h.currentUser(r)
	if user == nil {
		redirect(w, r, "/login?next="+base)
		return poll.Poll{}, "", false
	}
	p, err := h.polls.ByPublicID(r.Context(), pollID)
	if err != nil {
		h.domainError(w, r, err)
		return poll.Poll{}, "", false
	}
	if !h.canManage(r, p, user.ID) {
		h.renderError(w, r, http.StatusForbidden, "error.not_allowed")
		return poll.Poll{}, "", false
	}
	return p, base, true
}

// canManage: the creator manages their poll; space admins and the
// owner manage every poll of their space (members only their own).
func (h *Handler) canManage(r *http.Request, p poll.Poll, userID int64) bool {
	if p.CreatedByUserID == userID {
		return true
	}
	if p.SpaceID == 0 {
		return false
	}
	role, err := h.spaces.Membership(r.Context(), p.SpaceID, userID)
	return err == nil && role.AtLeast(space.RoleAdmin)
}

// ShowPollAdmin renders the organizer's control panel.
func (h *Handler) ShowPollAdmin(w http.ResponseWriter, r *http.Request) {
	p, base, ok := h.adminContext(w, r)
	if !ok {
		return
	}
	grid, err := h.pollProps(r, p, nil, "")
	if err != nil {
		h.domainError(w, r, err)
		return
	}
	grid.IsAdmin = true
	adminURL := ""
	if strings.Contains(base, "/admin/") {
		adminURL = h.baseURL + base
	}
	props := templates.AdminProps{
		Loc:            grid.Loc,
		User:           h.currentUser(r),
		Poll:           p,
		View:           grid.View,
		BasePath:       base,
		AdminURL:       adminURL,
		PublicURL:      h.baseURL + "/polls/" + p.PublicID,
		New:            r.URL.Query().Get("new") == "1",
		Saved:          r.URL.Query().Get("saved") == "1",
		FinalizedLabel: h.finalizedOptionLabel(r, p, grid.Loc.Lang, grid.TZ),
		MailEnabled:    h.mailer.Enabled(),
		Moved:          r.URL.Query().Get("moved") == "1",
		Edited:         r.URL.Query().Get("edited"),
	}
	if p.SpaceID != 0 {
		if sp, err := h.spaces.ByID(r.Context(), p.SpaceID); err == nil {
			props.SpaceName = sp.Name
		}
		if user := props.User; user != nil {
			if ms, err := h.spaces.ForUser(r.Context(), user.ID); err == nil {
				props.Spaces = ms
			}
		}
	}
	h.render(w, r, http.StatusOK, templates.AdminPage(props, grid))
}

// UpdatePoll saves the details form.
func (h *Handler) UpdatePoll(w http.ResponseWriter, r *http.Request) {
	p, base, ok := h.adminContext(w, r)
	if !ok {
		return
	}
	if !h.parseForm(w, r) {
		return
	}
	err := h.polls.UpdateDetails(r.Context(), p, poll.Details{
		Title:             r.PostForm.Get("title"),
		Description:       r.PostForm.Get("description"),
		Location:          r.PostForm.Get("location"),
		VideoURL:          r.PostForm.Get("video_url"),
		HideParticipants:  r.PostForm.Get("hide_participants") == "1",
		RequireVoterEmail: r.PostForm.Get("require_voter_email") == "1",
		AllowComments:     r.PostForm.Get("allow_comments") == "1",
		NotifyOrganizer:   r.PostForm.Get("notify_organizer") == "1",
	})
	if err != nil {
		h.domainError(w, r, err)
		return
	}
	redirect(w, r, base+"?saved=1")
}

// AddOptions appends options from the admin mini-form.
func (h *Handler) AddOptions(w http.ResponseWriter, r *http.Request) {
	p, base, ok := h.adminContext(w, r)
	if !ok {
		return
	}
	if !h.parseForm(w, r) {
		return
	}
	slots, dates, err := parseOptionRows(r.PostForm["option_date"], r.PostForm["option_start"], r.PostForm["option_duration"], p.Kind)
	if err == nil {
		err = h.polls.AddOptions(r.Context(), p, slots, dates, entryZone(r.PostForm.Get("tz"), p))
	}
	if err != nil {
		h.domainError(w, r, err)
		return
	}
	redirect(w, r, base+"?saved=1")
}

// entryZone is the zone the organizer typed new slot times in: the one
// the admin page displayed (posted back by the form), else the poll's.
func entryZone(tz string, p poll.Poll) *time.Location {
	if p.Kind == poll.KindTimed && poll.ValidTimezone(tz) {
		if loc, err := time.LoadLocation(tz); err == nil {
			return loc
		}
	}
	return p.TZ()
}

// pathID parses a numeric path segment.
func (h *Handler) pathID(w http.ResponseWriter, r *http.Request, name string) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue(name), 10, 64)
	if err != nil {
		h.renderError(w, r, http.StatusBadRequest, "error.bad_request")
		return 0, false
	}
	return id, true
}

// DeleteOption removes one option and its votes.
func (h *Handler) DeleteOption(w http.ResponseWriter, r *http.Request) {
	p, base, ok := h.adminContext(w, r)
	if !ok {
		return
	}
	id, ok := h.pathID(w, r, "optionID")
	if !ok {
		return
	}
	if err := h.polls.RemoveOption(r.Context(), p, id); err != nil {
		h.domainError(w, r, err)
		return
	}
	redirect(w, r, base)
}

// SetPollStatus pauses or resumes voting.
func (h *Handler) SetPollStatus(w http.ResponseWriter, r *http.Request) {
	p, base, ok := h.adminContext(w, r)
	if !ok {
		return
	}
	if !h.parseForm(w, r) {
		return
	}
	if err := h.polls.SetPaused(r.Context(), p, r.PostForm.Get("action") == "pause"); err != nil {
		h.domainError(w, r, err)
		return
	}
	redirect(w, r, base)
}

// AdminDeleteParticipant removes a voter.
func (h *Handler) AdminDeleteParticipant(w http.ResponseWriter, r *http.Request) {
	p, base, ok := h.adminContext(w, r)
	if !ok {
		return
	}
	id, ok := h.pathID(w, r, "participantID")
	if !ok {
		return
	}
	if err := h.polls.RemoveParticipant(r.Context(), p, id); err != nil {
		h.domainError(w, r, err)
		return
	}
	redirect(w, r, base)
}

// AdminDeleteComment removes any comment.
func (h *Handler) AdminDeleteComment(w http.ResponseWriter, r *http.Request) {
	p, base, ok := h.adminContext(w, r)
	if !ok {
		return
	}
	id, ok := h.pathID(w, r, "commentID")
	if !ok {
		return
	}
	if err := h.polls.RemoveComment(r.Context(), p, id); err != nil {
		h.domainError(w, r, err)
		return
	}
	redirect(w, r, base)
}

// RegenerateAdminToken rotates the admin link and lands on the new URL.
func (h *Handler) RegenerateAdminToken(w http.ResponseWriter, r *http.Request) {
	p, _, ok := h.adminContext(w, r)
	if !ok {
		return
	}
	fresh, err := h.polls.RegenerateAdminToken(r.Context(), p)
	if err != nil {
		h.domainError(w, r, err)
		return
	}
	redirect(w, r, "/polls/"+p.PublicID+"/admin/"+fresh+"?new=1")
}

// DeletePoll removes the poll entirely.
func (h *Handler) DeletePoll(w http.ResponseWriter, r *http.Request) {
	p, _, ok := h.adminContext(w, r)
	if !ok || !h.confirmed(w, r) {
		return
	}
	if err := h.polls.Delete(r.Context(), p); err != nil {
		h.domainError(w, r, err)
		return
	}
	redirect(w, r, "/")
}

// MovePoll puts a claimed poll in another space of the signed-in
// organizer. The target goes through the membership helper: one can
// only move a poll into a space one belongs to.
func (h *Handler) MovePoll(w http.ResponseWriter, r *http.Request) {
	p, base, ok := h.adminContext(w, r)
	if !ok {
		return
	}
	user := h.currentUser(r)
	if user == nil {
		redirect(w, r, "/login?next="+base)
		return
	}
	if !h.parseForm(w, r) {
		return
	}
	slug := r.PostForm.Get("space")
	if slug == "" {
		h.renderError(w, r, http.StatusBadRequest, "error.bad_request")
		return
	}
	sp, err := h.memberSpace(r, user, slug)
	if err != nil {
		h.spaceError(w, r, err)
		return
	}
	if sp.ID != p.SpaceID {
		if err := h.polls.Move(r.Context(), p, sp.ID); err != nil {
			h.domainError(w, r, err)
			return
		}
	}
	// Moving a poll out of reach (a space where one is a plain member,
	// someone else's poll) ends the /manage access: land on the poll.
	if moved, err := h.polls.ByPublicID(r.Context(), p.PublicID); err == nil && strings.HasSuffix(base, "/manage") && !h.canManage(r, moved, user.ID) {
		redirect(w, r, "/polls/"+p.PublicID)
		return
	}
	redirect(w, r, base+"?moved=1")
}

// ClaimPoll attaches a guest poll to the signed-in account. Reached
// through the capability URL: claiming is exactly the handover from
// link-based to account-based ownership.
func (h *Handler) ClaimPoll(w http.ResponseWriter, r *http.Request) {
	p, base, ok := h.adminContext(w, r)
	if !ok {
		return
	}
	user := h.currentUser(r)
	if user == nil {
		redirect(w, r, "/login?next="+base)
		return
	}
	if err := h.polls.Claim(r.Context(), p, user.ID, user.PersonalSpaceID); err != nil {
		h.domainError(w, r, err)
		return
	}
	redirect(w, r, base)
}

// ShowEditParticipant is the organizer's form to correct someone's
// answers.
func (h *Handler) ShowEditParticipant(w http.ResponseWriter, r *http.Request) {
	p, base, ok := h.adminContext(w, r)
	if !ok {
		return
	}
	id, ok := h.pathID(w, r, "participantID")
	if !ok {
		return
	}
	pa, err := h.polls.Participant(r.Context(), p, id)
	if err != nil {
		h.domainError(w, r, err)
		return
	}
	h.renderEditParticipant(w, r, http.StatusOK, p, base, pa, func(*templates.PollPageProps) {})
}

// renderEditParticipant renders the correction form; set adds what a
// refused submission echoes back.
func (h *Handler) renderEditParticipant(w http.ResponseWriter, r *http.Request, status int, p poll.Poll, base string, pa poll.Participant, set func(*templates.PollPageProps)) {
	grid, err := h.pollProps(r, p, &pa, "")
	if err != nil {
		h.domainError(w, r, err)
		return
	}
	grid.IsAdmin = true
	set(&grid)
	h.render(w, r, status, templates.EditParticipantPage(templates.AdminProps{
		Loc:         grid.Loc,
		User:        grid.User,
		Poll:        p,
		View:        grid.View,
		BasePath:    base,
		MailEnabled: h.mailer.Enabled(),
	}, grid))
}

// EditParticipant saves the organizer's correction and, when asked
// and possible, tells the participant by email.
func (h *Handler) EditParticipant(w http.ResponseWriter, r *http.Request) {
	p, base, ok := h.adminContext(w, r)
	if !ok {
		return
	}
	id, ok := h.pathID(w, r, "participantID")
	if !ok || !h.parseForm(w, r) {
		return
	}
	votes := parseVotes(r.PostForm)
	pa, err := h.polls.EditParticipant(r.Context(), p, id, r.PostForm.Get("name"), votes)
	if err != nil {
		status, msgID := errStatus(err)
		if status >= 500 || status == http.StatusNotFound {
			h.domainError(w, r, err)
			return
		}
		pa, perr := h.polls.Participant(r.Context(), p, id)
		if perr != nil {
			h.domainError(w, r, perr)
			return
		}
		h.renderEditParticipant(w, r, status, p, base, pa, func(g *templates.PollPageProps) {
			g.VoteError = g.Loc.T(msgID)
			g.VoteErrorField = errField(err)
			g.Draft = &templates.VoteDraft{Name: r.PostForm.Get("name"), Email: pa.Email, Votes: votes}
		})
		return
	}
	flash := "1"
	if r.PostForm.Get("notify") == "1" && pa.Email != "" && h.mailer.Enabled() {
		if err := h.mailAnswersEdited(r, p, pa); err != nil {
			h.log.ErrorContext(r.Context(), "send answers edited", "error", err)
			flash = "mailfailed"
		} else {
			flash = "notified"
		}
	}
	redirect(w, r, base+"?edited="+flash)
}

// mailAnswersEdited tells a participant the organizer changed their
// answers, listing them as they now stand, in the language they voted
// in. No edit link: it exists only hashed, and the email goes to an
// address the organizer did not prove.
func (h *Handler) mailAnswersEdited(r *http.Request, p poll.Poll, pa poll.Participant) error {
	loc := h.tr.Locale(pa.Locale, h.locale(r).Lang)
	v, err := h.polls.View(r.Context(), p)
	if err != nil {
		return err
	}
	var lines []string
	for _, o := range v.Options {
		answer := loc.T("vote.noanswer")
		if val, ok := v.Votes[pa.ID][o.ID]; ok {
			answer = loc.T(voteKey(val))
		}
		lines = append(lines, "• "+templates.OptionLabel(loc.Lang, o, p.TZ())+" — "+answer)
	}
	answers := strings.Join(lines, "\n")
	if p.Kind == poll.KindTimed {
		answers += "\n\n" + loc.TD("email.answers_edited.zone", map[string]any{"Zone": p.Timezone})
	}
	data := map[string]any{"Title": p.Title, "Name": pa.Name, "Answers": answers}
	return h.sendMail(r.Context(), pa.Email,
		loc.TD("email.answers_edited.subject", data), loc.TD("email.answers_edited.body", data),
		loc.T("email.cta_open"), h.baseURL+"/polls/"+p.PublicID,
	)
}

// voteKey is the message id naming a vote value.
func voteKey(v poll.VoteValue) string {
	switch v {
	case poll.VoteYes:
		return "vote.yes"
	case poll.VoteIfNeedBe:
		return "vote.ifneedbe"
	case poll.VoteNo:
		return "vote.no"
	}
	return "vote.noanswer"
}
