-- Being flagged (must_change_password) was not enough to protect an account
-- whose password leaked: the change-password page only asks for the current
-- password, so whoever cracked the leaked hash could log in and choose the
-- new one before the owner did.
--
-- This locks every account that is still flagged. '!locked' is neither a
-- 32-character MD5 digest nor a bcrypt hash, so checkPassword rejects every
-- password for it. The flag stays on: after recovery (see "Recovering a
-- locked account" in database.md) the owner must still pick a new password.

-- +goose Up
UPDATE users
SET password = '!locked' -- NOSONAR: not a credential, no password matches it
WHERE must_change_password;

-- +goose Down
-- Nothing to undo: the old hashes are gone on purpose.
SELECT 1;
