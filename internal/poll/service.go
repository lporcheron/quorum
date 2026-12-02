package poll

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/lporcheron/quorum/internal/ids"
	"github.com/lporcheron/quorum/internal/store"
	"github.com/lporcheron/quorum/internal/store/sqlite"
)

// DefaultRetentionDays is how long a poll lives without activity
// before the purge (M5) may collect it; every vote or comment pushes
// the horizon back. Spaces can override it per poll at creation time.
const DefaultRetentionDays = 180

// Service owns all poll operations.
type Service struct {
	store *store.Store
	now   func() time.Time
}

// NewService wires a Service; now is injectable for tests.
func NewService(st *store.Store, now func() time.Time) *Service {
	if now == nil {
		now = time.Now
	}
	return &Service{store: st, now: now}
}

// NewPoll is the creation input, options expressed in the poll's local
// wall-clock time (timed) or as civil dates (all-day).
type NewPoll struct {
	Title             string
	Description       string
	Location          string
	VideoURL          string
	Kind              Kind
	Timezone          string // required iff Kind == KindTimed
	HideParticipants  bool
	RequireVoterEmail bool
	AllowComments     bool
	NotifyOrganizer   bool
	Slots             []TimedSlot
	Dates             []Date
	// SpaceID/CreatedByUserID attach the poll to an account's space at
	// creation (0 for guest polls, claimable later).
	SpaceID         int64
	CreatedByUserID int64
	// RetentionDays overrides DefaultRetentionDays (0 = default),
	// typically from the space settings.
	RetentionDays int
}

// Details is the editable subset of a poll.
type Details struct {
	Title             string
	Description       string
	Location          string
	VideoURL          string
	HideParticipants  bool
	RequireVoterEmail bool
	AllowComments     bool
	NotifyOrganizer   bool
}

// Create validates and persists a poll with its options. It returns
// the poll and the admin token — the only time the token exists in
// clear on the server side.
func (s *Service) Create(ctx context.Context, in NewPoll) (Poll, string, error) {
	in.Title = strings.TrimSpace(in.Title)
	if in.Title == "" {
		return Poll{}, "", ErrTitleRequired
	}
	in.VideoURL = strings.TrimSpace(in.VideoURL)
	if !validVideoURL(in.VideoURL) {
		return Poll{}, "", ErrBadVideoURL
	}
	var loc *time.Location
	switch in.Kind {
	case KindTimed:
		if !ValidTimezone(in.Timezone) {
			return Poll{}, "", ErrBadTimezone
		}
		loc, _ = time.LoadLocation(in.Timezone)
		if len(in.Slots) == 0 {
			return Poll{}, "", ErrNoOptions
		}
	case KindAllDay:
		if len(in.Dates) == 0 {
			return Poll{}, "", ErrNoOptions
		}
	default:
		return Poll{}, "", fmt.Errorf("unknown poll kind %q", in.Kind)
	}

	now := s.now()
	adminToken := ids.Token()
	timezone := sql.NullString{}
	if in.Kind == KindTimed {
		timezone = sql.NullString{String: in.Timezone, Valid: true}
	}

	retentionDays := in.RetentionDays
	if retentionDays <= 0 {
		retentionDays = DefaultRetentionDays
	}
	var row sqlite.Poll
	err := s.store.Tx(ctx, func(q *sqlite.Queries) error {
		var err error
		row, err = q.CreatePoll(ctx, sqlite.CreatePollParams{
			PublicID:          ids.PublicID(),
			SpaceID:           nullInt64(in.SpaceID),
			CreatedByUserID:   nullInt64(in.CreatedByUserID),
			AdminTokenHash:    ids.HashToken(adminToken),
			Title:             in.Title,
			Description:       strings.TrimSpace(in.Description),
			Location:          strings.TrimSpace(in.Location),
			VideoUrl:          strings.TrimSpace(in.VideoURL),
			Kind:              string(in.Kind),
			Timezone:          timezone,
			HideParticipants:  boolInt(in.HideParticipants),
			RequireVoterEmail: boolInt(in.RequireVoterEmail),
			AllowComments:     boolInt(in.AllowComments),
			NotifyOrganizer:   boolInt(in.NotifyOrganizer),
			RetentionDays:     nullInt64(int64(in.RetentionDays)),
			DeletesAt:         sql.NullString{String: store.FormatTime(now.Add(time.Duration(retentionDays) * 24 * time.Hour)), Valid: true},
			CreatedAt:         store.FormatTime(now),
			UpdatedAt:         store.FormatTime(now),
		})
		if err != nil {
			return fmt.Errorf("insert poll: %w", err)
		}
		return insertOptions(ctx, q, row.ID, 0, in.Slots, in.Dates, loc)
	})
	if err != nil {
		return Poll{}, "", err
	}
	p, err := pollFromRow(row)
	return p, adminToken, err
}

// insertOptions appends slots/dates as options starting at position
// next, deduplicating and ordering chronologically first.
func insertOptions(ctx context.Context, q *sqlite.Queries, pollID int64, next int, slots []TimedSlot, dates []Date, loc *time.Location) error {
	type opt struct {
		startsAt sql.NullString
		duration sql.NullInt64
		date     sql.NullString
		sortKey  string
	}
	var opts []opt
	seen := make(map[string]bool)
	for _, slot := range slots {
		if slot.Duration <= 0 {
			return fmt.Errorf("%w: slot duration must be positive", ErrNoOptions)
		}
		start := store.FormatTime(slot.StartUTC(loc))
		key := fmt.Sprintf("%s/%d", start, slot.Duration)
		if seen[key] {
			continue
		}
		seen[key] = true
		opts = append(opts, opt{
			startsAt: sql.NullString{String: start, Valid: true},
			duration: sql.NullInt64{Int64: int64(slot.Duration / time.Minute), Valid: true},
			sortKey:  start,
		})
	}
	for _, d := range dates {
		key := d.String()
		if seen[key] {
			continue
		}
		seen[key] = true
		opts = append(opts, opt{
			date:    sql.NullString{String: d.String(), Valid: true},
			sortKey: d.String(),
		})
	}
	sort.Slice(opts, func(i, j int) bool { return opts[i].sortKey < opts[j].sortKey })

	for i, o := range opts {
		_, err := q.CreatePollOption(ctx, sqlite.CreatePollOptionParams{
			PollID:          pollID,
			StartsAt:        o.startsAt,
			DurationMinutes: o.duration,
			AllDayDate:      o.date,
			Position:        int64(next + i),
		})
		if err != nil {
			if strings.Contains(err.Error(), "UNIQUE") {
				return ErrDuplicateOption
			}
			return fmt.Errorf("insert option: %w", err)
		}
	}
	return nil
}

// ByPublicID loads a poll for its public page.
func (s *Service) ByPublicID(ctx context.Context, publicID string) (Poll, error) {
	row, err := s.store.GetPollByPublicID(ctx, publicID)
	if errors.Is(err, sql.ErrNoRows) {
		return Poll{}, ErrNotFound
	}
	if err != nil {
		return Poll{}, fmt.Errorf("get poll: %w", err)
	}
	return pollFromRow(row)
}

// Admin loads a poll iff the capability token matches; possession of
// the admin URL is the only authorization in M1.
func (s *Service) Admin(ctx context.Context, publicID, token string) (Poll, error) {
	p, err := s.ByPublicID(ctx, publicID)
	if err != nil {
		return Poll{}, err
	}
	if !ids.MatchesHash(token, p.adminTokenHash) {
		return Poll{}, ErrForbidden
	}
	return p, nil
}

// View assembles everything the poll page shows.
func (s *Service) View(ctx context.Context, p Poll) (View, error) {
	rows, err := s.store.ListPollOptions(ctx, p.ID)
	if err != nil {
		return View{}, fmt.Errorf("list options: %w", err)
	}
	v := View{Votes: make(map[int64]map[int64]VoteValue)}
	for _, r := range rows {
		o, err := optionFromRow(r)
		if err != nil {
			return View{}, err
		}
		v.Options = append(v.Options, o)
	}

	prows, err := s.store.ListPollParticipants(ctx, p.ID)
	if err != nil {
		return View{}, fmt.Errorf("list participants: %w", err)
	}
	for _, r := range prows {
		pa, err := participantFromRow(r)
		if err != nil {
			return View{}, err
		}
		v.Participants = append(v.Participants, pa)
	}

	vrows, err := s.store.ListPollVotes(ctx, p.ID)
	if err != nil {
		return View{}, fmt.Errorf("list votes: %w", err)
	}
	records := make([]VoteRecord, 0, len(vrows))
	for _, r := range vrows {
		val, ok := ParseVoteValue(r.Value)
		if !ok {
			continue
		}
		records = append(records, VoteRecord{ParticipantID: r.ParticipantID, OptionID: r.OptionID, Value: val})
		m := v.Votes[r.ParticipantID]
		if m == nil {
			m = make(map[int64]VoteValue)
			v.Votes[r.ParticipantID] = m
		}
		m[r.OptionID] = val
	}
	v.Tallies = ComputeTallies(v.Options, len(v.Participants), records)
	MarkDecision(v.Tallies, p)

	crows, err := s.store.ListPollComments(ctx, p.ID)
	if err != nil {
		return View{}, fmt.Errorf("list comments: %w", err)
	}
	for _, r := range crows {
		c, err := commentFromRow(r)
		if err != nil {
			return View{}, err
		}
		v.Comments = append(v.Comments, c)
	}
	return v, nil
}

// ParticipantByToken resolves a personal edit link, scoped to p.
func (s *Service) ParticipantByToken(ctx context.Context, p Poll, token string) (Participant, error) {
	row, err := s.store.GetParticipantByEditTokenHash(ctx, ids.HashToken(token))
	if errors.Is(err, sql.ErrNoRows) {
		return Participant{}, ErrNotFound
	}
	if err != nil {
		return Participant{}, fmt.Errorf("get participant: %w", err)
	}
	if row.PollID != p.ID {
		return Participant{}, ErrNotFound
	}
	return participantFromRow(row)
}

// validVotes keeps only known options with well-formed values. A ballot
// must answer at least one of them: an empty one adds a row that counts
// for nothing. Unanswered options stay "no answer".
func (s *Service) validVotes(ctx context.Context, p Poll, votes map[int64]VoteValue) (map[int64]VoteValue, error) {
	rows, err := s.store.ListPollOptions(ctx, p.ID)
	if err != nil {
		return nil, fmt.Errorf("list options: %w", err)
	}
	valid := make(map[int64]VoteValue, len(votes))
	for _, r := range rows {
		if val, ok := votes[r.ID]; ok {
			valid[r.ID] = val
		}
	}
	if len(valid) == 0 {
		return nil, ErrNoAnswer
	}
	return valid, nil
}

func checkVoter(p Poll, name, email string) (string, string, error) {
	name = strings.TrimSpace(name)
	email = strings.ToLower(strings.TrimSpace(email))
	if !p.Open() {
		return "", "", ErrPollClosed
	}
	if name == "" {
		return "", "", ErrNameRequired
	}
	if p.RequireVoterEmail && email == "" {
		return "", "", ErrEmailRequired
	}
	if email != "" && !validEmail(email) {
		return "", "", ErrBadEmail
	}
	return name, email, nil
}

// ParticipantForUser returns the row a signed-in account voted with on
// this poll, or ErrNotFound. A row the account's verified address
// voted before it was signed in (a guest ballot, an imported poll) is
// the account's too: it is linked on first sight, so the visitor finds
// their answers ready to edit instead of a blank ballot. Proof of the
// address is what the account already holds — the same rule that
// merges sign-in identities.
func (s *Service) ParticipantForUser(ctx context.Context, p Poll, userID int64, accountEmail string) (Participant, error) {
	row, err := s.store.GetParticipantByUser(ctx, sqlite.GetParticipantByUserParams{
		PollID: p.ID, UserID: nullInt64(userID),
	})
	if errors.Is(err, sql.ErrNoRows) {
		return s.linkByEmail(ctx, p, userID, accountEmail)
	}
	if err != nil {
		return Participant{}, fmt.Errorf("get participant by user: %w", err)
	}
	return participantFromRow(row)
}

// linkByEmail attaches the oldest unlinked row voted with email to the
// account, or reports ErrNotFound.
func (s *Service) linkByEmail(ctx context.Context, p Poll, userID int64, email string) (Participant, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	if email == "" || userID == 0 {
		return Participant{}, ErrNotFound
	}
	row, err := s.store.GetUnlinkedParticipantByEmail(ctx, sqlite.GetUnlinkedParticipantByEmailParams{
		PollID: p.ID, Email: nullString(email),
	})
	if errors.Is(err, sql.ErrNoRows) {
		return Participant{}, ErrNotFound
	}
	if err != nil {
		return Participant{}, fmt.Errorf("get participant by email: %w", err)
	}
	n, err := s.store.LinkParticipantUser(ctx, sqlite.LinkParticipantUserParams{
		UserID: nullInt64(userID), ID: row.ID,
	})
	if err != nil {
		return Participant{}, fmt.Errorf("link participant: %w", err)
	}
	if n == 0 {
		// Linked by a concurrent request in between: read it again.
		return s.ParticipantForUser(ctx, p, userID, "")
	}
	row.UserID = nullInt64(userID)
	return participantFromRow(row)
}

// Join records a first-time voter and returns their personal edit
// token — shown once, stored hashed. A signed-in account votes at most
// once per poll: when it already has a row, Join updates that row and
// returns an empty token (the account, not a link, is the way back).
func (s *Service) Join(ctx context.Context, p Poll, v Voter, votes map[int64]VoteValue) (Participant, string, error) {
	if v.UserID != 0 {
		existing, err := s.ParticipantForUser(ctx, p, v.UserID, v.AccountEmail)
		if err == nil {
			if err := s.UpdateVotes(ctx, p, existing, v, votes); err != nil {
				return Participant{}, "", err
			}
			return existing, "", nil
		}
		if !errors.Is(err, ErrNotFound) {
			return Participant{}, "", err
		}
	}
	name, email, err := checkVoter(p, v.Name, v.Email)
	if err != nil {
		return Participant{}, "", err
	}
	votes, err = s.validVotes(ctx, p, votes)
	if err != nil {
		return Participant{}, "", err
	}

	now := s.now()
	editToken := ids.Token()
	var row sqlite.Participant
	err = s.store.Tx(ctx, func(q *sqlite.Queries) error {
		var err error
		row, err = q.CreateParticipant(ctx, sqlite.CreateParticipantParams{
			PublicID:      ids.PublicID(),
			PollID:        p.ID,
			Name:          name,
			Email:         nullString(email),
			UserID:        nullInt64(v.UserID),
			Locale:        nullString(v.Locale),
			EditTokenHash: ids.HashToken(editToken),
			CreatedAt:     store.FormatTime(now),
			UpdatedAt:     store.FormatTime(now),
		})
		if err != nil {
			return fmt.Errorf("insert participant: %w", err)
		}
		if err := insertVotes(ctx, q, row.ID, votes, now); err != nil {
			return err
		}
		return extendRetention(ctx, q, p, now)
	})
	if err != nil {
		return Participant{}, "", err
	}
	pa, err := participantFromRow(row)
	return pa, editToken, err
}

// UpdateVotes replaces a participant's votes (and name/email) — the
// personal edit link flow. Options absent from votes become "no answer".
func (s *Service) UpdateVotes(ctx context.Context, p Poll, participant Participant, v Voter, votes map[int64]VoteValue) error {
	name, email, err := checkVoter(p, v.Name, v.Email)
	if err != nil {
		return err
	}
	votes, err = s.validVotes(ctx, p, votes)
	if err != nil {
		return err
	}

	now := s.now()
	return s.store.Tx(ctx, func(q *sqlite.Queries) error {
		if err := q.UpdateParticipant(ctx, sqlite.UpdateParticipantParams{
			ID:        participant.ID,
			Name:      name,
			Email:     nullString(email),
			Locale:    nullString(v.Locale),
			UpdatedAt: store.FormatTime(now),
		}); err != nil {
			return fmt.Errorf("update participant: %w", err)
		}
		if err := q.DeleteParticipantVotes(ctx, participant.ID); err != nil {
			return fmt.Errorf("clear votes: %w", err)
		}
		if err := insertVotes(ctx, q, participant.ID, votes, now); err != nil {
			return err
		}
		return extendRetention(ctx, q, p, now)
	})
}

// Participant returns one row of p by internal id, or ErrNotFound.
func (s *Service) Participant(ctx context.Context, p Poll, participantID int64) (Participant, error) {
	row, err := s.store.GetParticipant(ctx, sqlite.GetParticipantParams{ID: participantID, PollID: p.ID})
	if errors.Is(err, sql.ErrNoRows) {
		return Participant{}, ErrNotFound
	}
	if err != nil {
		return Participant{}, fmt.Errorf("get participant: %w", err)
	}
	return participantFromRow(row)
}

// EditParticipant is the organizer correcting someone's row: a new
// name and ballot, the participant's email and language untouched.
// Unlike the voter's own edit it works whatever the poll's state — an
// answer that changes after the decision still matters to whoever
// counts heads. Options absent from votes become "no answer".
func (s *Service) EditParticipant(ctx context.Context, p Poll, participantID int64, name string, votes map[int64]VoteValue) (Participant, error) {
	pa, err := s.Participant(ctx, p, participantID)
	if err != nil {
		return Participant{}, err
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return Participant{}, ErrNameRequired
	}
	votes, err = s.validVotes(ctx, p, votes)
	if err != nil {
		return Participant{}, err
	}
	now := s.now()
	err = s.store.Tx(ctx, func(q *sqlite.Queries) error {
		if err := q.UpdateParticipant(ctx, sqlite.UpdateParticipantParams{
			ID:        pa.ID,
			Name:      name,
			Email:     nullString(pa.Email),
			Locale:    nullString(pa.Locale),
			UpdatedAt: store.FormatTime(now),
		}); err != nil {
			return fmt.Errorf("update participant: %w", err)
		}
		if err := q.DeleteParticipantVotes(ctx, pa.ID); err != nil {
			return fmt.Errorf("clear votes: %w", err)
		}
		if err := insertVotes(ctx, q, pa.ID, votes, now); err != nil {
			return err
		}
		return extendRetention(ctx, q, p, now)
	})
	if err != nil {
		return Participant{}, err
	}
	pa.Name = name
	return pa, nil
}

func insertVotes(ctx context.Context, q *sqlite.Queries, participantID int64, votes map[int64]VoteValue, now time.Time) error {
	for optionID, val := range votes {
		if err := q.UpsertVote(ctx, sqlite.UpsertVoteParams{
			ParticipantID: participantID,
			OptionID:      optionID,
			Value:         string(val),
			UpdatedAt:     store.FormatTime(now),
		}); err != nil {
			return fmt.Errorf("insert vote: %w", err)
		}
	}
	return nil
}

func extendRetention(ctx context.Context, q *sqlite.Queries, p Poll, now time.Time) error {
	if err := q.ExtendPollRetention(ctx, sqlite.ExtendPollRetentionParams{
		ID:        p.ID,
		DeletesAt: sql.NullString{String: store.FormatTime(now.Add(time.Duration(p.RetentionDays) * 24 * time.Hour)), Valid: true},
	}); err != nil {
		return fmt.Errorf("extend retention: %w", err)
	}
	return nil
}

// RemoveParticipant deletes a voter and their votes (admin action, or
// the participant leaving via their edit link).
func (s *Service) RemoveParticipant(ctx context.Context, p Poll, participantID int64) error {
	if err := s.store.DeleteParticipant(ctx, sqlite.DeleteParticipantParams{ID: participantID, PollID: p.ID}); err != nil {
		return fmt.Errorf("delete participant: %w", err)
	}
	return nil
}

// UpdateDetails edits the poll header fields.
func (s *Service) UpdateDetails(ctx context.Context, p Poll, in Details) error {
	in.Title = strings.TrimSpace(in.Title)
	if in.Title == "" {
		return ErrTitleRequired
	}
	in.VideoURL = strings.TrimSpace(in.VideoURL)
	if !validVideoURL(in.VideoURL) {
		return ErrBadVideoURL
	}
	err := s.store.UpdatePollDetails(ctx, sqlite.UpdatePollDetailsParams{
		ID:                p.ID,
		Title:             in.Title,
		Description:       strings.TrimSpace(in.Description),
		Location:          strings.TrimSpace(in.Location),
		VideoUrl:          strings.TrimSpace(in.VideoURL),
		HideParticipants:  boolInt(in.HideParticipants),
		RequireVoterEmail: boolInt(in.RequireVoterEmail),
		AllowComments:     boolInt(in.AllowComments),
		NotifyOrganizer:   boolInt(in.NotifyOrganizer),
		UpdatedAt:         store.FormatTime(s.now()),
	})
	if err != nil {
		return fmt.Errorf("update poll: %w", err)
	}
	return nil
}

// AddOptions appends options to an existing poll (admin action).
// Slot times are read in loc, the zone the organizer typed them in
// (nil means the poll's own zone).
func (s *Service) AddOptions(ctx context.Context, p Poll, slots []TimedSlot, dates []Date, loc *time.Location) error {
	if p.Decided() {
		return ErrDecided
	}
	if p.Kind == KindTimed && len(dates) > 0 || p.Kind == KindAllDay && len(slots) > 0 {
		return fmt.Errorf("%w: option kind does not match poll kind", ErrDuplicateOption)
	}
	if len(slots)+len(dates) == 0 {
		return ErrNoOptions
	}
	return s.store.Tx(ctx, func(q *sqlite.Queries) error {
		maxPos, err := q.MaxPollOptionPosition(ctx, p.ID)
		if err != nil {
			return fmt.Errorf("max position: %w", err)
		}
		if loc == nil {
			loc = p.TZ()
		}
		return insertOptions(ctx, q, p.ID, int(maxPos)+1, slots, dates, loc)
	})
}

// RemoveOption deletes an option; votes cascade away with it. A decided
// poll keeps its options: deleting the chosen one would leave a
// finalized poll without a date.
func (s *Service) RemoveOption(ctx context.Context, p Poll, optionID int64) error {
	if p.Decided() {
		return ErrDecided
	}
	if err := s.store.DeletePollOption(ctx, sqlite.DeletePollOptionParams{ID: optionID, PollID: p.ID}); err != nil {
		return fmt.Errorf("delete option: %w", err)
	}
	return nil
}

// SetPaused toggles voting between live and paused. A decided poll
// stays decided: resuming a finalized one would reopen voting with the
// decision still set, and finalize → resume → finalize would re-mail
// every participant as often as anyone cares to click.
func (s *Service) SetPaused(ctx context.Context, p Poll, paused bool) error {
	if p.Status != StatusLive && p.Status != StatusPaused {
		return ErrNotPausable
	}
	status := StatusLive
	if paused {
		status = StatusPaused
	}
	err := s.store.UpdatePollStatus(ctx, sqlite.UpdatePollStatusParams{
		ID:        p.ID,
		Status:    string(status),
		UpdatedAt: store.FormatTime(s.now()),
	})
	if err != nil {
		return fmt.Errorf("update status: %w", err)
	}
	return nil
}

// Finalize closes the poll on the chosen option.
func (s *Service) Finalize(ctx context.Context, p Poll, optionID int64) (Option, error) {
	if p.Status != StatusLive && p.Status != StatusPaused {
		return Option{}, ErrNotFinalizable
	}
	o, err := s.OptionByID(ctx, p, optionID)
	if err != nil {
		return Option{}, err
	}
	// The status test sits in the UPDATE itself: two concurrent submits
	// both saw a live poll, only one may decide (and mail everyone).
	n, err := s.store.FinalizePoll(ctx, sqlite.FinalizePollParams{
		ID:                p.ID,
		FinalizedOptionID: nullInt64(optionID),
		UpdatedAt:         store.FormatTime(s.now()),
	})
	if err != nil {
		return Option{}, fmt.Errorf("finalize poll: %w", err)
	}
	if n == 0 {
		return Option{}, ErrNotFinalizable
	}
	return o, nil
}

// Reopen undoes a decision: the poll goes back to live voting with no
// chosen option. It returns the option that had been chosen, so the
// caller can withdraw the invitation sent for it (zero if that option
// is gone).
func (s *Service) Reopen(ctx context.Context, p Poll) (Option, error) {
	if p.Status != StatusFinalized {
		return Option{}, ErrNotFinalized
	}
	chosen, err := s.FinalizedOption(ctx, p)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return Option{}, err
	}
	// Guarded in the UPDATE: of two concurrent reopens only one goes
	// through, so the withdrawal is mailed once.
	n, err := s.store.ReopenPoll(ctx, sqlite.ReopenPollParams{
		ID:        p.ID,
		UpdatedAt: store.FormatTime(s.now()),
	})
	if err != nil {
		return Option{}, fmt.Errorf("reopen poll: %w", err)
	}
	if n == 0 {
		return Option{}, ErrNotFinalized
	}
	return chosen, nil
}

// OptionByID loads one option of the poll.
func (s *Service) OptionByID(ctx context.Context, p Poll, optionID int64) (Option, error) {
	row, err := s.store.GetPollOption(ctx, sqlite.GetPollOptionParams{ID: optionID, PollID: p.ID})
	if errors.Is(err, sql.ErrNoRows) {
		return Option{}, ErrNotFound
	}
	if err != nil {
		return Option{}, fmt.Errorf("get option: %w", err)
	}
	return optionFromRow(row)
}

// CancelEvent cancels a finalized event; the chosen option is kept so
// the CANCEL calendar object can reference it.
func (s *Service) CancelEvent(ctx context.Context, p Poll) error {
	if p.Status != StatusFinalized {
		return ErrNotFinalized
	}
	n, err := s.store.CancelPollEvent(ctx, sqlite.CancelPollEventParams{
		ID:        p.ID,
		UpdatedAt: store.FormatTime(s.now()),
	})
	if err != nil {
		return fmt.Errorf("cancel event: %w", err)
	}
	if n == 0 {
		return ErrNotFinalized
	}
	return nil
}

// FinalizedOption loads the chosen option of a finalized poll.
func (s *Service) FinalizedOption(ctx context.Context, p Poll) (Option, error) {
	if p.FinalizedOptionID == 0 {
		return Option{}, ErrNotFinalized
	}
	row, err := s.store.GetPollOption(ctx, sqlite.GetPollOptionParams{ID: p.FinalizedOptionID, PollID: p.ID})
	if errors.Is(err, sql.ErrNoRows) {
		return Option{}, ErrNotFound
	}
	if err != nil {
		return Option{}, fmt.Errorf("get finalized option: %w", err)
	}
	return optionFromRow(row)
}

// Expired lists polls past their retention horizon, oldest first.
func (s *Service) Expired(ctx context.Context, limit int) ([]Poll, error) {
	rows, err := s.store.ListExpiredPolls(ctx, sqlite.ListExpiredPollsParams{
		Now:     sql.NullString{String: store.FormatTime(s.now()), Valid: true},
		MaxRows: int64(limit),
	})
	if err != nil {
		return nil, fmt.Errorf("list expired polls: %w", err)
	}
	return pollsFromRows(rows)
}

// NeedingReminder lists claimed polls expiring within the window whose
// organizer has not been warned yet.
func (s *Service) NeedingReminder(ctx context.Context, within time.Duration, limit int) ([]Poll, error) {
	rows, err := s.store.ListPollsNeedingReminder(ctx, sqlite.ListPollsNeedingReminderParams{
		Soon:    sql.NullString{String: store.FormatTime(s.now().Add(within)), Valid: true},
		MaxRows: int64(limit),
	})
	if err != nil {
		return nil, fmt.Errorf("list polls needing reminder: %w", err)
	}
	return pollsFromRows(rows)
}

// MarkReminded records that the expiry warning went out.
func (s *Service) MarkReminded(ctx context.Context, p Poll) error {
	err := s.store.MarkPollReminded(ctx, sqlite.MarkPollRemindedParams{
		ID:         p.ID,
		RemindedAt: sql.NullString{String: store.FormatTime(s.now()), Valid: true},
	})
	if err != nil {
		return fmt.Errorf("mark poll reminded: %w", err)
	}
	return nil
}

// Delete removes the poll and everything under it.
func (s *Service) Delete(ctx context.Context, p Poll) error {
	if err := s.store.DeletePoll(ctx, p.ID); err != nil {
		return fmt.Errorf("delete poll: %w", err)
	}
	return nil
}

// RegenerateAdminToken invalidates the current admin link and returns
// a fresh token.
func (s *Service) RegenerateAdminToken(ctx context.Context, p Poll) (string, error) {
	token := ids.Token()
	err := s.store.UpdatePollAdminTokenHash(ctx, sqlite.UpdatePollAdminTokenHashParams{
		ID:             p.ID,
		AdminTokenHash: ids.HashToken(token),
		UpdatedAt:      store.FormatTime(s.now()),
	})
	if err != nil {
		return "", fmt.Errorf("rotate admin token: %w", err)
	}
	return token, nil
}

// AddComment posts a comment; participant is nil for a drive-by
// commenter who only gives a name.
// userID links the comment to a signed-in account (0 for guests), so
// that deleting the account erases it.
func (s *Service) AddComment(ctx context.Context, p Poll, participant *Participant, userID int64, authorName, body string) (Comment, error) {
	if !p.AllowComments {
		return Comment{}, ErrCommentsDisabled
	}
	body = strings.TrimSpace(body)
	if body == "" {
		return Comment{}, ErrBodyRequired
	}
	authorName = strings.TrimSpace(authorName)
	participantID := sql.NullInt64{}
	if participant != nil {
		authorName = participant.Name
		participantID = sql.NullInt64{Int64: participant.ID, Valid: true}
	}
	if authorName == "" {
		return Comment{}, ErrNameRequired
	}

	now := s.now()
	var row sqlite.Comment
	err := s.store.Tx(ctx, func(q *sqlite.Queries) error {
		var err error
		row, err = q.CreateComment(ctx, sqlite.CreateCommentParams{
			PublicID:      ids.PublicID(),
			PollID:        p.ID,
			ParticipantID: participantID,
			UserID:        nullInt64(userID),
			AuthorName:    authorName,
			Body:          body,
			CreatedAt:     store.FormatTime(now),
		})
		if err != nil {
			return fmt.Errorf("insert comment: %w", err)
		}
		return extendRetention(ctx, q, p, now)
	})
	if err != nil {
		return Comment{}, err
	}
	return commentFromRow(row)
}

// RemoveComment deletes any comment (admin action).
func (s *Service) RemoveComment(ctx context.Context, p Poll, commentID int64) error {
	if err := s.store.DeleteComment(ctx, sqlite.DeleteCommentParams{ID: commentID, PollID: p.ID}); err != nil {
		return fmt.Errorf("delete comment: %w", err)
	}
	return nil
}

// RemoveOwnComment deletes a comment iff it belongs to the participant.
func (s *Service) RemoveOwnComment(ctx context.Context, p Poll, participant Participant, commentID int64) error {
	row, err := s.store.GetComment(ctx, sqlite.GetCommentParams{ID: commentID, PollID: p.ID})
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return fmt.Errorf("get comment: %w", err)
	}
	if !row.ParticipantID.Valid || row.ParticipantID.Int64 != participant.ID {
		return ErrForbidden
	}
	return s.RemoveComment(ctx, p, commentID)
}

// Claim attaches a guest poll to an account and its personal space.
// Fails once claimed: ownership never silently moves.
func (s *Service) Claim(ctx context.Context, p Poll, userID, spaceID int64) error {
	n, err := s.store.ClaimPoll(ctx, sqlite.ClaimPollParams{
		ID:        p.ID,
		UserID:    nullInt64(userID),
		SpaceID:   nullInt64(spaceID),
		UpdatedAt: store.FormatTime(s.now()),
	})
	if err != nil {
		return fmt.Errorf("claim poll: %w", err)
	}
	if n != 1 {
		return ErrForbidden
	}
	return nil
}

// Move puts a claimed poll in another space. Who may do it — an
// organizer of the poll who is a member of the target — is the
// caller's check, through the space membership helper. An unclaimed
// guest poll has no space to leave: claiming it is the way in.
func (s *Service) Move(ctx context.Context, p Poll, spaceID int64) error {
	if spaceID == 0 {
		return ErrNotFound
	}
	n, err := s.store.MovePoll(ctx, sqlite.MovePollParams{
		ID:        p.ID,
		SpaceID:   nullInt64(spaceID),
		UpdatedAt: store.FormatTime(s.now()),
	})
	if err != nil {
		return fmt.Errorf("move poll: %w", err)
	}
	if n != 1 {
		return ErrForbidden
	}
	return nil
}

// ListByCreator returns the polls owned by a user, newest first.
func (s *Service) ListByCreator(ctx context.Context, userID int64) ([]Poll, error) {
	rows, err := s.store.ListPollsByCreator(ctx, nullInt64(userID))
	if err != nil {
		return nil, fmt.Errorf("list polls by creator: %w", err)
	}
	return pollsFromRows(rows)
}

// SpacePoll is a poll listed in a space, with its creator's name.
type SpacePoll struct {
	Poll
	OwnerName string
}

// ListBySpace returns a space's polls, newest first. The caller is
// responsible for the membership check (internal/space owns it).
func (s *Service) ListBySpace(ctx context.Context, spaceID int64) ([]SpacePoll, error) {
	rows, err := s.store.ListPollsBySpace(ctx, nullInt64(spaceID))
	if err != nil {
		return nil, fmt.Errorf("list polls by space: %w", err)
	}
	out := make([]SpacePoll, 0, len(rows))
	for _, r := range rows {
		p, err := pollFromRow(r.Poll)
		if err != nil {
			return nil, err
		}
		out = append(out, SpacePoll{Poll: p, OwnerName: r.OwnerName.String})
	}
	return out, nil
}

// ListVotedBy returns the polls where the user voted, newest first,
// including rows voted with the account's address and not linked yet.
func (s *Service) ListVotedBy(ctx context.Context, userID int64, accountEmail string) ([]Poll, error) {
	rows, err := s.store.ListPollsVotedByUser(ctx, sqlite.ListPollsVotedByUserParams{
		UserID: nullInt64(userID), Email: nullString(strings.ToLower(accountEmail)),
	})
	if err != nil {
		return nil, fmt.Errorf("list voted polls: %w", err)
	}
	return pollsFromRows(rows)
}

func pollsFromRows(rows []sqlite.Poll) ([]Poll, error) {
	out := make([]Poll, 0, len(rows))
	for _, r := range rows {
		p, err := pollFromRow(r)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, nil
}

func nullInt64(n int64) sql.NullInt64 {
	if n == 0 {
		return sql.NullInt64{}
	}
	return sql.NullInt64{Int64: n, Valid: true}
}

func boolInt(b bool) int64 {
	if b {
		return 1
	}
	return 0
}

func nullString(s string) sql.NullString {
	if s == "" {
		return sql.NullString{}
	}
	return sql.NullString{String: s, Valid: true}
}
