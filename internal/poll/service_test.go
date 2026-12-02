package poll

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/lporcheron/quorum/internal/ids"
	"github.com/lporcheron/quorum/internal/store"
	"github.com/lporcheron/quorum/internal/store/sqlite"
	"github.com/lporcheron/quorum/internal/store/storetest"
)

var testNow = time.Date(2026, time.July, 29, 10, 0, 0, 0, time.UTC)

func newTestService(t *testing.T) (context.Context, *Service) {
	t.Helper()
	ctx := context.Background()
	_, st := storetest.Open(t)
	return ctx, NewService(st, func() time.Time { return testNow })
}

func createTimedPoll(t *testing.T, ctx context.Context, s *Service) (Poll, string) {
	t.Helper()
	p, adminToken, err := s.Create(ctx, NewPoll{
		Title:         "Team dinner",
		Kind:          KindTimed,
		Timezone:      "Europe/Paris",
		AllowComments: true,
		Slots: []TimedSlot{
			{Date: Date{2026, time.September, 12}, Hour: 19, Duration: 2 * time.Hour},
			{Date: Date{2026, time.September, 13}, Hour: 19, Duration: 2 * time.Hour},
		},
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	return p, adminToken
}

func TestCreateValidation(t *testing.T) {
	ctx, s := newTestService(t)

	cases := []struct {
		name string
		in   NewPoll
		want error
	}{
		{"empty title", NewPoll{Kind: KindAllDay, Dates: []Date{{2026, 9, 1}}}, ErrTitleRequired},
		{"no options", NewPoll{Title: "x", Kind: KindAllDay}, ErrNoOptions},
		{"no slots", NewPoll{Title: "x", Kind: KindTimed, Timezone: "Europe/Paris"}, ErrNoOptions},
		{"bad tz", NewPoll{Title: "x", Kind: KindTimed, Timezone: "Mars/Olympus", Slots: []TimedSlot{{Date: Date{2026, 9, 1}, Hour: 10, Duration: time.Hour}}}, ErrBadTimezone},
		{"local tz", NewPoll{Title: "x", Kind: KindTimed, Timezone: "Local", Slots: []TimedSlot{{Date: Date{2026, 9, 1}, Hour: 10, Duration: time.Hour}}}, ErrBadTimezone},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, _, err := s.Create(ctx, tc.in); !errors.Is(err, tc.want) {
				t.Errorf("err = %v, want %v", err, tc.want)
			}
		})
	}
}

func TestCreateStoresUTCAndDeduplicates(t *testing.T) {
	ctx, s := newTestService(t)
	p, _, err := s.Create(ctx, NewPoll{
		Title:    "Standup",
		Kind:     KindTimed,
		Timezone: "Europe/Paris",
		Slots: []TimedSlot{
			{Date: Date{2026, time.September, 12}, Hour: 19, Duration: time.Hour},
			{Date: Date{2026, time.September, 12}, Hour: 19, Duration: time.Hour}, // duplicate
			{Date: Date{2026, time.September, 11}, Hour: 19, Duration: time.Hour},
		},
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	v, err := s.View(ctx, p)
	if err != nil {
		t.Fatalf("View: %v", err)
	}
	if len(v.Options) != 2 {
		t.Fatalf("len(options) = %d, want 2 (deduplicated)", len(v.Options))
	}
	// Chronological order, and 19:00 CEST == 17:00 UTC.
	if got := v.Options[0].StartsAt.Format(time.RFC3339); got != "2026-09-11T17:00:00Z" {
		t.Errorf("first option starts %s, want 2026-09-11T17:00:00Z", got)
	}
	if p.Timezone != "Europe/Paris" || v.Options[0].AllDay() {
		t.Errorf("poll shape wrong: tz=%q allday=%v", p.Timezone, v.Options[0].AllDay())
	}
}

func TestAdminToken(t *testing.T) {
	ctx, s := newTestService(t)
	p, adminToken := createTimedPoll(t, ctx, s)

	if _, err := s.Admin(ctx, p.PublicID, adminToken); err != nil {
		t.Fatalf("Admin with valid token: %v", err)
	}
	if _, err := s.Admin(ctx, p.PublicID, "wrong-token"); !errors.Is(err, ErrForbidden) {
		t.Errorf("wrong token: err = %v, want ErrForbidden", err)
	}
	if _, err := s.Admin(ctx, "nonexistent", adminToken); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown poll: err = %v, want ErrNotFound", err)
	}

	fresh, err := s.RegenerateAdminToken(ctx, p)
	if err != nil {
		t.Fatalf("RegenerateAdminToken: %v", err)
	}
	if _, err := s.Admin(ctx, p.PublicID, adminToken); !errors.Is(err, ErrForbidden) {
		t.Errorf("old token still works after rotation")
	}
	if _, err := s.Admin(ctx, p.PublicID, fresh); err != nil {
		t.Errorf("fresh token rejected: %v", err)
	}
}

func TestJoinVoteEditFlow(t *testing.T) {
	ctx, s := newTestService(t)
	p, _ := createTimedPoll(t, ctx, s)
	v, _ := s.View(ctx, p)
	opt1, opt2 := v.Options[0].ID, v.Options[1].ID

	alice, aliceToken, err := s.Join(ctx, p, Voter{Name: "Alice", Email: "alice@example.com"}, map[int64]VoteValue{opt1: VoteYes, opt2: VoteNo})
	if err != nil {
		t.Fatalf("Join: %v", err)
	}
	_, _, err = s.Join(ctx, p, Voter{Name: "Bob"}, map[int64]VoteValue{opt1: VoteIfNeedBe, opt2: VoteYes, 99999: VoteYes})
	if err != nil {
		t.Fatalf("Join bob: %v", err)
	}

	v, err = s.View(ctx, p)
	if err != nil {
		t.Fatalf("View: %v", err)
	}
	if len(v.Participants) != 2 || len(v.Votes) != 2 {
		t.Fatalf("participants = %d votes = %d", len(v.Participants), len(v.Votes))
	}
	if v.Votes[alice.ID][opt1] != VoteYes {
		t.Errorf("alice vote = %v", v.Votes[alice.ID][opt1])
	}
	if _, ok := v.Votes[v.Participants[1].ID][99999]; ok {
		t.Error("vote on foreign option id was stored")
	}
	// opt1: 1 yes + 1 ifneedbe; opt2: 1 yes + 1 no → opt1 wins on tiebreak.
	if !v.Tallies[0].Winner || v.Tallies[1].Winner {
		t.Errorf("tallies = %+v", v.Tallies)
	}

	// Alice comes back through her personal link and flips her votes.
	got, err := s.ParticipantByToken(ctx, p, aliceToken)
	if err != nil || got.ID != alice.ID {
		t.Fatalf("ParticipantByToken: %v (got %+v)", err, got)
	}
	if err := s.UpdateVotes(ctx, p, got, Voter{Name: "Alice L.", Email: "alice@example.com"}, map[int64]VoteValue{opt2: VoteYes}); err != nil {
		t.Fatalf("UpdateVotes: %v", err)
	}
	v, _ = s.View(ctx, p)
	if v.Votes[alice.ID][opt2] != VoteYes {
		t.Errorf("updated vote = %v", v.Votes[alice.ID][opt2])
	}
	if _, ok := v.Votes[alice.ID][opt1]; ok {
		t.Error("opt1 vote should be gone (no answer) after update")
	}
	if v.Participants[0].Name != "Alice L." {
		t.Errorf("name = %q", v.Participants[0].Name)
	}

	if _, err := s.ParticipantByToken(ctx, p, "bogus"); !errors.Is(err, ErrNotFound) {
		t.Errorf("bogus token: %v", err)
	}
}

func TestJoinValidation(t *testing.T) {
	ctx, s := newTestService(t)
	p, _ := createTimedPoll(t, ctx, s)

	// A ballot that answers nothing (or only unknown options) adds a
	// row that counts for nothing: refused.
	for _, votes := range []map[int64]VoteValue{nil, {99999: VoteYes}} {
		if _, _, err := s.Join(ctx, p, Voter{Name: "Blank"}, votes); !errors.Is(err, ErrNoAnswer) {
			t.Errorf("Join(%v): %v, want ErrNoAnswer", votes, err)
		}
	}
	if _, _, err := s.Join(ctx, p, Voter{Name: "  "}, nil); !errors.Is(err, ErrNameRequired) {
		t.Errorf("blank name: %v", err)
	}

	strict, _, err := s.Create(ctx, NewPoll{
		Title: "Strict", Kind: KindAllDay, RequireVoterEmail: true,
		Dates: []Date{{2026, time.September, 1}},
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if _, _, err := s.Join(ctx, strict, Voter{Name: "Carol"}, nil); !errors.Is(err, ErrEmailRequired) {
		t.Errorf("missing required email: %v", err)
	}
	if _, _, err := s.Join(ctx, strict, Voter{Name: "Carol", Email: "not-an-email"}, nil); !errors.Is(err, ErrBadEmail) {
		t.Errorf("malformed required email: %v", err)
	}
	// An optional email is still validated when given: it ends up in
	// calendar invitations, where a CR/LF would forge properties.
	for _, bad := range []string{
		"a@b.c\r\nEND:VEVENT\r\nBEGIN:VEVENT",
		"Eve <eve@example.com>",
		"not-an-email",
	} {
		if _, _, err := s.Join(ctx, p, Voter{Name: "Dave", Email: bad}, nil); !errors.Is(err, ErrBadEmail) {
			t.Errorf("Join(email %q): %v, want ErrBadEmail", bad, err)
		}
	}

	if err := s.SetPaused(ctx, p, true); err != nil {
		t.Fatalf("SetPaused: %v", err)
	}
	paused, _ := s.ByPublicID(ctx, p.PublicID)
	if _, _, err := s.Join(ctx, paused, Voter{Name: "Dave"}, nil); !errors.Is(err, ErrPollClosed) {
		t.Errorf("paused poll accepted a vote: %v", err)
	}
}

func TestOptionManagement(t *testing.T) {
	ctx, s := newTestService(t)
	p, _ := createTimedPoll(t, ctx, s)
	v, _ := s.View(ctx, p)

	// Add an option later; existing participants get "no answer" on it.
	if _, _, err := s.Join(ctx, p, Voter{Name: "Alice"}, map[int64]VoteValue{v.Options[0].ID: VoteYes}); err != nil {
		t.Fatalf("Join: %v", err)
	}
	err := s.AddOptions(ctx, p, []TimedSlot{{Date: Date{2026, time.September, 14}, Hour: 19, Duration: 2 * time.Hour}}, nil, nil)
	if err != nil {
		t.Fatalf("AddOptions: %v", err)
	}
	v, _ = s.View(ctx, p)
	if len(v.Options) != 3 {
		t.Fatalf("len(options) = %d, want 3", len(v.Options))
	}
	if v.Tallies[2].NoAnswer != 1 {
		t.Errorf("new option NoAnswer = %d, want 1", v.Tallies[2].NoAnswer)
	}
	// Kind mismatch is rejected.
	if err := s.AddOptions(ctx, p, nil, []Date{{2026, time.September, 20}}, nil); err == nil {
		t.Error("all-day date accepted on a timed poll")
	}

	// Times typed by an organizer viewing another zone are read in that
	// zone: 19:00 in New York (EDT) is 23:00 UTC, not 17:00 (Paris).
	ny, _ := time.LoadLocation("America/New_York")
	if err := s.AddOptions(ctx, p, []TimedSlot{{Date: Date{2026, time.September, 15}, Hour: 19, Duration: time.Hour}}, nil, ny); err != nil {
		t.Fatalf("AddOptions in New York: %v", err)
	}
	v, _ = s.View(ctx, p)
	if got, want := v.Options[3].StartsAt, time.Date(2026, time.September, 15, 23, 0, 0, 0, time.UTC); !got.Equal(want) {
		t.Errorf("New York slot starts %v, want %v", got, want)
	}

	// Removing an option cascades its votes away.
	if err := s.RemoveOption(ctx, p, v.Options[0].ID); err != nil {
		t.Fatalf("RemoveOption: %v", err)
	}
	v, _ = s.View(ctx, p)
	if len(v.Options) != 3 {
		t.Fatalf("len(options) = %d after removal", len(v.Options))
	}
	for _, m := range v.Votes {
		if len(m) != 0 {
			t.Errorf("votes survived option removal: %v", m)
		}
	}
}

func TestComments(t *testing.T) {
	ctx, s := newTestService(t)
	p, _ := createTimedPoll(t, ctx, s)

	v, _ := s.View(ctx, p)
	alice, _, err := s.Join(ctx, p, Voter{Name: "Alice"}, map[int64]VoteValue{v.Options[0].ID: VoteYes})
	if err != nil {
		t.Fatalf("Join: %v", err)
	}
	c1, err := s.AddComment(ctx, p, &alice, 0, "ignored", "I prefer Saturday")
	if err != nil {
		t.Fatalf("AddComment: %v", err)
	}
	if c1.AuthorName != "Alice" || c1.ParticipantID != alice.ID {
		t.Errorf("participant comment attribution: %+v", c1)
	}
	c2, err := s.AddComment(ctx, p, nil, 0, "Drive-by", "Either works")
	if err != nil {
		t.Fatalf("AddComment anonymous: %v", err)
	}

	if _, err := s.AddComment(ctx, p, nil, 0, "", "hello"); !errors.Is(err, ErrNameRequired) {
		t.Errorf("anonymous comment without name: %v", err)
	}
	if _, err := s.AddComment(ctx, p, &alice, 0, "", "  "); !errors.Is(err, ErrBodyRequired) {
		t.Errorf("empty body: %v", err)
	}

	// Alice deletes her own comment but not the other one.
	if err := s.RemoveOwnComment(ctx, p, alice, c2.ID); !errors.Is(err, ErrForbidden) {
		t.Errorf("deleting someone else's comment: %v", err)
	}
	if err := s.RemoveOwnComment(ctx, p, alice, c1.ID); err != nil {
		t.Errorf("deleting own comment: %v", err)
	}

	noComments, _, err := s.Create(ctx, NewPoll{
		Title: "Silent", Kind: KindAllDay, Dates: []Date{{2026, time.October, 1}},
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if _, err := s.AddComment(ctx, noComments, nil, 0, "X", "hi"); !errors.Is(err, ErrCommentsDisabled) {
		t.Errorf("comment on disabled poll: %v", err)
	}
}

func TestDeletePollCascades(t *testing.T) {
	ctx, s := newTestService(t)
	p, _ := createTimedPoll(t, ctx, s)
	v, _ := s.View(ctx, p)
	if _, _, err := s.Join(ctx, p, Voter{Name: "Alice"}, map[int64]VoteValue{v.Options[0].ID: VoteYes}); err != nil {
		t.Fatalf("Join: %v", err)
	}
	if err := s.Delete(ctx, p); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, err := s.ByPublicID(ctx, p.PublicID); !errors.Is(err, ErrNotFound) {
		t.Errorf("poll still there: %v", err)
	}
}

func TestVideoURLValidation(t *testing.T) {
	ctx, s := newTestService(t)
	base := NewPoll{Title: "Call", Kind: KindAllDay, Dates: []Date{{2026, time.September, 1}}}
	for _, tc := range []struct {
		url string
		ok  bool
	}{
		{"", true},
		{"https://meet.example.com/abc", true},
		{"  http://visio.example.org/room  ", true},
		{"javascript:alert(1)", false},
		{"meet.example.com/abc", false},
		{"https://meet.example.com/x\r\nSUMMARY:Forged", false},
		{"https://", false},
	} {
		in := base
		in.VideoURL = tc.url
		_, _, err := s.Create(ctx, in)
		if tc.ok && err != nil {
			t.Errorf("Create(video %q): %v", tc.url, err)
		}
		if !tc.ok && !errors.Is(err, ErrBadVideoURL) {
			t.Errorf("Create(video %q): %v, want ErrBadVideoURL", tc.url, err)
		}
	}
	p, _, err := s.Create(ctx, base)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.UpdateDetails(ctx, p, Details{Title: "Call", VideoURL: "ftp://x.example"}); !errors.Is(err, ErrBadVideoURL) {
		t.Errorf("UpdateDetails(ftp): %v, want ErrBadVideoURL", err)
	}
}

// TestDecidedPollStaysDecided: pause/resume only moves between live
// and paused. Resuming a finalized poll would reopen voting and let
// finalize be replayed to re-mail every participant.
func TestDecidedPollStaysDecided(t *testing.T) {
	ctx, s := newTestService(t)
	p, _, err := s.Create(ctx, NewPoll{Title: "Decided", Kind: KindAllDay, Dates: []Date{{2026, time.September, 1}}})
	if err != nil {
		t.Fatal(err)
	}
	v, err := s.View(ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Finalize(ctx, p, v.Options[0].ID); err != nil {
		t.Fatalf("Finalize: %v", err)
	}
	p, err = s.ByPublicID(ctx, p.PublicID)
	if err != nil {
		t.Fatal(err)
	}
	for _, paused := range []bool{false, true} {
		if err := s.SetPaused(ctx, p, paused); !errors.Is(err, ErrNotPausable) {
			t.Errorf("SetPaused(%v) on a finalized poll: %v, want ErrNotPausable", paused, err)
		}
	}
	if p, _ = s.ByPublicID(ctx, p.PublicID); p.Status != StatusFinalized {
		t.Errorf("status = %s, want finalized", p.Status)
	}
}

// TestSignedInVoterKeepsOneRow: an account votes once per poll. A
// second ballot updates the same row instead of adding a duplicate,
// and ParticipantForUser finds it for the returning visitor.
func TestSignedInVoterKeepsOneRow(t *testing.T) {
	ctx, s := newTestService(t)
	p, _, err := s.Create(ctx, NewPoll{Title: "Once", Kind: KindAllDay, Dates: []Date{{2026, time.September, 1}}})
	if err != nil {
		t.Fatal(err)
	}
	v, err := s.View(ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	opt := v.Options[0].ID
	// The account needs a real users row: the column is a foreign key.
	uid := createTestUser(t, s, "voter@example.com")

	first, token, err := s.Join(ctx, p, Voter{Name: "Alice", UserID: uid, Locale: "fr"}, map[int64]VoteValue{opt: VoteNo})
	if err != nil || token == "" {
		t.Fatalf("first Join: token %q, err %v", token, err)
	}
	again, token, err := s.Join(ctx, p, Voter{Name: "Alice B.", UserID: uid, Locale: "fr"}, map[int64]VoteValue{opt: VoteYes})
	if err != nil {
		t.Fatalf("second Join: %v", err)
	}
	if token != "" || again.ID != first.ID {
		t.Errorf("second Join: participant %d token %q, want the same row and no new link", again.ID, token)
	}
	v, err = s.View(ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	if len(v.Participants) != 1 || v.Votes[first.ID][opt] != VoteYes || v.Participants[0].Name != "Alice B." {
		t.Errorf("after re-vote: %d participants, vote %q", len(v.Participants), v.Votes[first.ID][opt])
	}
	if v.Participants[0].Locale != "fr" {
		t.Errorf("locale = %q, want fr", v.Participants[0].Locale)
	}
	if got, err := s.ParticipantForUser(ctx, p, uid, ""); err != nil || got.ID != first.ID {
		t.Errorf("ParticipantForUser = %d, %v", got.ID, err)
	}
	if _, err := s.ParticipantForUser(ctx, p, uid+1, ""); !errors.Is(err, ErrNotFound) {
		t.Errorf("stranger: %v, want ErrNotFound", err)
	}
}

// TestAccountFindsRowVotedWithItsEmail: a ballot cast as a guest with
// the account's address (or imported from Rallly) becomes the account's
// row once the account opens the poll; another address, or a row
// already linked to someone else, is never taken over.
func TestAccountFindsRowVotedWithItsEmail(t *testing.T) {
	ctx, s := newTestService(t)
	p, _, err := s.Create(ctx, NewPoll{Title: "Merge", Kind: KindAllDay, Dates: []Date{{2026, time.September, 1}}})
	if err != nil {
		t.Fatal(err)
	}
	v, err := s.View(ctx, p)
	if err != nil {
		t.Fatal(err)
	}
	opt := v.Options[0].ID
	uid := createTestUser(t, s, "me@example.com")
	other := createTestUser(t, s, "other@example.com")

	guest, _, err := s.Join(ctx, p, Voter{Name: "Me", Email: "Me@Example.com"}, map[int64]VoteValue{opt: VoteYes})
	if err != nil {
		t.Fatal(err)
	}
	if polls, err := s.ListVotedBy(ctx, uid, "me@example.com"); err != nil || len(polls) != 1 {
		t.Errorf("ListVotedBy before linking = %d polls, %v; want the unlinked row counted", len(polls), err)
	}
	if _, err := s.ParticipantForUser(ctx, p, other, "other@example.com"); !errors.Is(err, ErrNotFound) {
		t.Errorf("another address: %v, want ErrNotFound", err)
	}
	got, err := s.ParticipantForUser(ctx, p, uid, "ME@example.com ")
	if err != nil || got.ID != guest.ID {
		t.Fatalf("ParticipantForUser = %d, %v; want the guest row %d", got.ID, err, guest.ID)
	}
	// Linked now: found by account alone, and a ballot updates it.
	if got, err := s.ParticipantForUser(ctx, p, uid, ""); err != nil || got.ID != guest.ID {
		t.Errorf("after linking = %d, %v", got.ID, err)
	}
	again, token, err := s.Join(ctx, p, Voter{Name: "Me", UserID: uid, AccountEmail: "me@example.com"}, map[int64]VoteValue{opt: VoteNo})
	if err != nil || token != "" || again.ID != guest.ID {
		t.Errorf("account ballot: row %d token %q err %v; want the linked row updated", again.ID, token, err)
	}
	// Someone else's linked row with the same address stays theirs.
	if _, err := s.ParticipantForUser(ctx, p, other, "me@example.com"); !errors.Is(err, ErrNotFound) {
		t.Errorf("linked row taken over: %v", err)
	}
	if v, _ = s.View(ctx, p); len(v.Participants) != 1 || v.Votes[guest.ID][opt] != VoteNo {
		t.Errorf("after merge: %d participants, vote %q", len(v.Participants), v.Votes[guest.ID][opt])
	}
}

func createTestUser(t *testing.T, s *Service, email string) int64 {
	t.Helper()
	u, err := s.store.CreateUser(context.Background(), sqlite.CreateUserParams{
		PublicID: ids.PublicID(), Email: email, Name: email, Locale: "en", Timezone: "UTC",
		CreatedAt: store.FormatTime(testNow),
	})
	if err != nil {
		t.Fatal(err)
	}
	return u.ID
}

// TestDecidedPollFreezesOptions: once finalized, options can be neither
// added nor removed — removing the chosen one would orphan the decision.
func TestDecidedPollFreezesOptions(t *testing.T) {
	ctx, s := newTestService(t)
	p, _ := createTimedPoll(t, ctx, s)
	v, _ := s.View(ctx, p)
	if _, err := s.Finalize(ctx, p, v.Options[0].ID); err != nil {
		t.Fatalf("Finalize: %v", err)
	}
	p, _ = s.ByPublicID(ctx, p.PublicID)

	if err := s.RemoveOption(ctx, p, v.Options[0].ID); !errors.Is(err, ErrDecided) {
		t.Errorf("RemoveOption on a finalized poll: %v, want ErrDecided", err)
	}
	slot := []TimedSlot{{Date: Date{2026, time.September, 20}, Hour: 19, Duration: time.Hour}}
	if err := s.AddOptions(ctx, p, slot, nil, nil); !errors.Is(err, ErrDecided) {
		t.Errorf("AddOptions on a finalized poll: %v, want ErrDecided", err)
	}
	if v, _ = s.View(ctx, p); len(v.Options) != 2 {
		t.Errorf("options = %d, want 2", len(v.Options))
	}
}

// TestDecisionsApplyOnce: a decision checked against a stale snapshot
// (two tabs, a resubmitted form) must not apply twice — each would mail
// every participant.
func TestDecisionsApplyOnce(t *testing.T) {
	ctx, s := newTestService(t)
	p, _ := createTimedPoll(t, ctx, s)
	v, _ := s.View(ctx, p)
	stale := p // both requests loaded the live poll
	if _, err := s.Finalize(ctx, p, v.Options[0].ID); err != nil {
		t.Fatalf("Finalize: %v", err)
	}
	if _, err := s.Finalize(ctx, stale, v.Options[1].ID); !errors.Is(err, ErrNotFinalizable) {
		t.Errorf("second Finalize on a stale snapshot: %v, want ErrNotFinalizable", err)
	}

	decided, _ := s.ByPublicID(ctx, p.PublicID)
	if _, err := s.Reopen(ctx, decided); err != nil {
		t.Fatalf("Reopen: %v", err)
	}
	if _, err := s.Reopen(ctx, decided); !errors.Is(err, ErrNotFinalized) {
		t.Errorf("second Reopen on a stale snapshot: %v, want ErrNotFinalized", err)
	}
}
