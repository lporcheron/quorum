-- name: CreatePoll :one
INSERT INTO polls (
    public_id, space_id, created_by_user_id, admin_token_hash,
    title, description, location, video_url,
    kind, timezone, hide_participants, require_voter_email, allow_comments,
    notify_organizer, retention_days, deletes_at, created_at, updated_at
) VALUES (
    @public_id, @space_id, @created_by_user_id, @admin_token_hash,
    @title, @description, @location, @video_url,
    @kind, @timezone, @hide_participants, @require_voter_email, @allow_comments,
    @notify_organizer, @retention_days, @deletes_at, @created_at, @updated_at
)
RETURNING *;

-- name: GetPollByPublicID :one
SELECT * FROM polls WHERE public_id = @public_id;

-- name: UpdatePollDetails :exec
UPDATE polls SET
    title = @title,
    description = @description,
    location = @location,
    video_url = @video_url,
    hide_participants = @hide_participants,
    require_voter_email = @require_voter_email,
    allow_comments = @allow_comments,
    notify_organizer = @notify_organizer,
    updated_at = @updated_at
WHERE id = @id;

-- name: UpdatePollStatus :exec
UPDATE polls SET status = @status, updated_at = @updated_at WHERE id = @id;

-- name: FinalizePoll :execrows
UPDATE polls SET status = 'finalized', finalized_option_id = @finalized_option_id,
    event_sequence = event_sequence + 1, updated_at = @updated_at
WHERE id = @id AND status IN ('live', 'paused');

-- name: ReopenPoll :execrows
UPDATE polls SET status = 'live', finalized_option_id = NULL,
    event_sequence = event_sequence + 1, updated_at = @updated_at
WHERE id = @id AND status = 'finalized';

-- name: CancelPollEvent :execrows
UPDATE polls SET status = 'cancelled', event_sequence = event_sequence + 1, updated_at = @updated_at
WHERE id = @id AND status = 'finalized';

-- name: UpdatePollAdminTokenHash :exec
UPDATE polls SET admin_token_hash = @admin_token_hash, updated_at = @updated_at WHERE id = @id;

-- name: ExtendPollRetention :exec
UPDATE polls SET deletes_at = @deletes_at WHERE id = @id;

-- name: DeletePoll :exec
DELETE FROM polls WHERE id = @id;

-- name: ClaimPoll :execrows
UPDATE polls SET created_by_user_id = @user_id, space_id = @space_id, updated_at = @updated_at
WHERE id = @id AND created_by_user_id IS NULL;

-- name: ListPollsByCreator :many
SELECT * FROM polls WHERE created_by_user_id = @user_id ORDER BY created_at DESC;

-- name: ListPollsVotedByUser :many
-- Rows voted with the account's address but not linked yet count too:
-- opening the poll links them (poll.Service.ParticipantForAccount).
SELECT polls.* FROM polls
WHERE polls.id IN (
  SELECT participants.poll_id FROM participants
  WHERE participants.user_id = @user_id
     OR (participants.user_id IS NULL AND participants.email = @email)
)
ORDER BY polls.created_at DESC;

-- name: MovePoll :execrows
UPDATE polls SET space_id = @space_id, updated_at = @updated_at
WHERE id = @id AND created_by_user_id IS NOT NULL;
