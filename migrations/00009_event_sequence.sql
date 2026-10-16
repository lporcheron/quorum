-- Revision number of the decided event, the iCalendar SEQUENCE of the
-- invitations and cancellations sent for it. Every decision, reopening
-- or cancellation bumps it, so the newest message always outranks the
-- ones calendars already hold, whatever order the mail queue sends
-- them in.

-- +goose Up

ALTER TABLE polls ADD COLUMN event_sequence INTEGER NOT NULL DEFAULT 0;

-- +goose Down

ALTER TABLE polls DROP COLUMN event_sequence;
