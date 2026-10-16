package handler

import (
	"errors"
	"net/http"

	"github.com/lporcheron/quorum/internal/auth"
	"github.com/lporcheron/quorum/web/templates"
)

// ShowAccount renders the account page.
func (h *Handler) ShowAccount(w http.ResponseWriter, r *http.Request) {
	user := h.currentUser(r)
	if user == nil {
		redirect(w, r, "/login?next=/account")
		return
	}
	h.render(w, r, http.StatusOK, templates.AccountPage(templates.AccountProps{
		Loc:     h.locale(r),
		User:    user,
		Locales: auth.Locales,
		Saved:   r.URL.Query().Get("saved") == "1",
	}))
}

// UpdateAccount saves the display name and language. The language also
// becomes this browser's, so the page answers in it right away.
func (h *Handler) UpdateAccount(w http.ResponseWriter, r *http.Request) {
	user := h.currentUser(r)
	if user == nil {
		redirect(w, r, "/login?next=/account")
		return
	}
	if !h.parseForm(w, r) {
		return
	}
	name, lang := r.PostForm.Get("name"), r.PostForm.Get("locale")
	if err := h.auth.UpdateSettings(r.Context(), user.ID, name, lang); err != nil {
		status, msgID := http.StatusUnprocessableEntity, ""
		switch {
		case errors.Is(err, auth.ErrNameRequired):
			msgID = "error.display_name_required"
		case errors.Is(err, auth.ErrNameTooLong):
			msgID = "error.display_name_too_long"
		case errors.Is(err, auth.ErrBadLocale):
			msgID = "error.bad_request"
		default:
			h.authError(w, r, err)
			return
		}
		loc := h.locale(r)
		draft := *user
		draft.Name = name
		h.render(w, r, status, templates.AccountPage(templates.AccountProps{
			Loc: loc, User: user, Draft: &draft, Locales: auth.Locales, Error: loc.T(msgID),
		}))
		return
	}
	setLangCookie(w, lang)
	redirect(w, r, "/account?saved=1")
}

// DeleteAccount erases the account and ends the session.
func (h *Handler) DeleteAccount(w http.ResponseWriter, r *http.Request) {
	user := h.currentUser(r)
	if user == nil {
		redirect(w, r, "/login?next=/account")
		return
	}
	if !h.confirmed(w, r) {
		return
	}
	if err := h.auth.DeleteAccount(r.Context(), user.ID); err != nil {
		if errors.Is(err, auth.ErrOwnsSharedSpace) {
			h.renderError(w, r, http.StatusConflict, "error.owns_shared_space")
			return
		}
		h.authError(w, r, err)
		return
	}
	if err := h.sessions.Destroy(r.Context()); err != nil {
		h.log.ErrorContext(r.Context(), "destroy session after account deletion", "error", err)
	}
	redirect(w, r, "/")
}
