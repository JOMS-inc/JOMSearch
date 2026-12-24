-- The old SQLite database in our public git history holds 9 accounts (see
-- migration 2). Flagging them was not enough: the change-password page only
-- asks for the current password, so whoever cracked a leaked password could
-- log in and choose the new one before the owner did.
--
-- This locks those 9. '!locked' is neither a 32-character MD5 digest nor a
-- bcrypt hash, so checkPassword rejects every password for it. The flag stays
-- on, so an account that is opened again (see "Locked accounts" in
-- database.md) must still get a new password.
--
-- They are picked by id, not by "looks like MD5": a login turns MD5 into
-- bcrypt, and that account would be missed. An account that is no longer
-- flagged already has a new password, so it is left alone. We can't tell who
-- chose that password, so check after the deploy that all 9 are locked.

-- +goose Up
UPDATE users
SET password = '!locked' -- NOSONAR: not a credential, no password matches it
WHERE must_change_password
  AND id IN (1, 3, 4, 5, 6, 7, 8, 9, 10);

-- +goose Down
-- Nothing to undo: the old hashes are gone on purpose.
SELECT 1;
