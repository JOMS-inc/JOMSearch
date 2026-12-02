-- The legacy SQLite database (db/whoknows.db) was committed to our public
-- GitHub repo, including unsalted MD5 password hashes. It is removed from
-- the repo now, but stays in git history, so those hashes must be treated as
-- leaked. MD5 without a salt is cracked in seconds for common passwords.
--
-- Rather than rewrite history, make the leaked hashes useless: every user
-- whose password is still a bare MD5 hash must choose a new password at
-- their next login (RequirePasswordChange, the same flow as the breach).
-- Rows created by this app are always bcrypt ("$2..."), so only legacy rows
-- match.

-- +goose Up
UPDATE users
SET must_change_password = TRUE
WHERE password ~ '^[0-9a-fA-F]{32}$';

-- +goose Down
-- Nothing to undo: we can't know which users were flagged before, and
-- un-flagging users with leaked hashes would be unsafe anyway.
SELECT 1;
