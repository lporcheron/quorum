package notify

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lporcheron/quorum/internal/auth"
	"github.com/lporcheron/quorum/internal/i18n"
	"github.com/lporcheron/quorum/internal/job"
	"github.com/lporcheron/quorum/internal/mail"
	"github.com/lporcheron/quorum/internal/poll"
	"github.com/lporcheron/quorum/internal/store/storetest"
)

var testNow = time.Date(2026, time.July, 29, 10, 0, 0, 0, time.UTC)

type recordingMailer struct {
	mu   sync.Mutex
	sent []mail.Message
}

func (m *recordingMailer) Enabled() bool { return true }

func (m *recordingMailer) Send(_ context.Context, msg mail.Message) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sent = append(m.sent, msg)
	return nil
}

type fixture struct {
	ctx    context.Context
	polls  *poll.Service
	n      *Notifier
	mailer *recordingMailer
	p      poll.Poll
	opts   []poll.Option
}

// newFixture: a two-slot poll with one voter who left an address.
func newFixture(t *testing.T) *fixture {
	t.Helper()
	_, st := storetest.Open(t)
	tr, err := i18n.New()
	if err != nil {
		t.Fatal(err)
	}
	clock := func() time.Time { return testNow }
	f := &fixture{ctx: context.Background(), polls: poll.NewService(st, clock), mailer: &recordingMailer{}}
	users := auth.NewService(st, clock, auth.Policy{})
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	f.n = New(log, job.NewQueue(st, clock), f.mailer, f.polls, users, tr, "https://quorum.example", "quorum@example.com", nil, clock)
	f.p, _, err = f.polls.Create(f.ctx, poll.NewPoll{
		Title: "Retro", Kind: poll.KindTimed, Timezone: "Europe/Paris",
		Slots: []poll.TimedSlot{
			{Date: poll.Date{Year: 2026, Month: time.September, Day: 12}, Hour: 19, Duration: time.Hour},
			{Date: poll.Date{Year: 2026, Month: time.September, Day: 13}, Hour: 19, Duration: time.Hour},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	v, _ := f.polls.View(f.ctx, f.p)
	f.opts = v.Options
	if _, _, err := f.polls.Join(f.ctx, f.p, poll.Voter{Name: "Bob", Email: "bob@example.com"}, map[int64]poll.VoteValue{f.opts[0].ID: poll.VoteYes}); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *fixture) fresh(t *testing.T) poll.Poll {
	t.Helper()
	p, err := f.polls.ByPublicID(f.ctx, f.p.PublicID)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// decideThenReopen finalizes on the first slot and reopens; it returns
// the withdrawal payload the reopening queued for Bob.
func (f *fixture) decideThenReopen(t *testing.T) eventPayload {
	t.Helper()
	if _, err := f.polls.Finalize(f.ctx, f.fresh(t), f.opts[0].ID); err != nil {
		t.Fatal(err)
	}
	withdrawn, err := f.polls.Reopen(f.ctx, f.fresh(t))
	if err != nil {
		t.Fatal(err)
	}
	return eventPayload{PollID: f.p.PublicID, To: "bob@example.com", Locale: "en",
		Reopened: true, OptionID: withdrawn.ID, Withdrawn: snapshotOf(withdrawn), Sequence: f.fresh(t).EventSequence}
}

func (f *fixture) handle(t *testing.T, pl eventPayload) {
	t.Helper()
	raw, _ := json.Marshal(pl)
	if err := f.n.handleEvent(f.ctx, raw); err != nil {
		t.Fatalf("handleEvent: %v", err)
	}
}

// TestWithdrawalSkippedWhenTheDateIsBack: reopened, then decided again
// on the same date before the queued withdrawal went out — sending it
// now would cancel the live decision.
func TestWithdrawalSkippedWhenTheDateIsBack(t *testing.T) {
	f := newFixture(t)
	pl := f.decideThenReopen(t)
	if _, err := f.polls.Finalize(f.ctx, f.fresh(t), f.opts[0].ID); err != nil {
		t.Fatal(err)
	}
	f.handle(t, pl)
	if len(f.mailer.sent) != 0 {
		t.Errorf("withdrawal sent for the date that is decided again: %q", f.mailer.sent[0].Subject)
	}

	// Decided again on another date: the old one is still withdrawn.
	f2 := newFixture(t)
	pl = f2.decideThenReopen(t)
	if _, err := f2.polls.Finalize(f2.ctx, f2.fresh(t), f2.opts[1].ID); err != nil {
		t.Fatal(err)
	}
	f2.handle(t, pl)
	if len(f2.mailer.sent) != 1 || !strings.Contains(string(f2.mailer.sent[0].Attachments[0].Content), "METHOD:CANCEL") {
		t.Errorf("withdrawal of a replaced date not sent")
	}
}

// TestWithdrawalSurvivesTheOptionsDeletion: once reopened, the poll is
// live and its old date can be deleted before the queued withdrawal
// runs. The cancellation must still go out, from the snapshot.
func TestWithdrawalSurvivesTheOptionsDeletion(t *testing.T) {
	f := newFixture(t)
	pl := f.decideThenReopen(t)
	if err := f.polls.RemoveOption(f.ctx, f.fresh(t), f.opts[0].ID); err != nil {
		t.Fatal(err)
	}
	f.handle(t, pl)
	if len(f.mailer.sent) != 1 {
		t.Fatalf("sent %d messages, want the withdrawal", len(f.mailer.sent))
	}
	ics := string(f.mailer.sent[0].Attachments[0].Content)
	// 19:00 Paris (CEST) on 12 September = 17:00 UTC.
	for _, want := range []string{"METHOD:CANCEL", "DTSTART:20260912T170000Z"} {
		if !strings.Contains(ics, want) {
			t.Errorf("withdrawal lacks %q:\n%s", want, ics)
		}
	}
}
