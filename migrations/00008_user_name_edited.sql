-- Set once a user renames themselves on the account page: from then on
-- a sign-in no longer overwrites the name with the provider's.

-- +goose Up

ALTER TABLE users ADD COLUMN name_edited INTEGER NOT NULL DEFAULT 0;

-- +goose Down

ALTER TABLE users DROP COLUMN name_edited;
