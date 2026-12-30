-- A local account and a directory account can have the same name: the sign-in page asks which one is meant.
CREATE UNIQUE INDEX IF NOT EXISTS users_email_realm ON users (lower(email), COALESCE(realm_id, 0));
DROP INDEX IF EXISTS users_email_lower;
