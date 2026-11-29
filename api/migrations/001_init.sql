-- One account per person for every nelsul.com app (Cotinha, Games Night, ...).
-- Apps keep their own data and point at an account by its id.
CREATE EXTENSION IF NOT EXISTS citext;

CREATE TABLE accounts (
    id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    email       citext NOT NULL UNIQUE,
    name        text NOT NULL DEFAULT '',
    handle      citext UNIQUE CHECK (handle ~ '^[a-z0-9._]{3,20}$'),
    avatar_key  text,
    created_at  timestamptz NOT NULL DEFAULT now(),
    updated_at  timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE login_codes (
    email       citext PRIMARY KEY,
    code_hash   text NOT NULL,
    attempts    int NOT NULL DEFAULT 0,
    sent_at     timestamptz NOT NULL DEFAULT now(),
    expires_at  timestamptz NOT NULL
);

-- The session cookie is set on the parent domain, so one login works in every app.
CREATE TABLE sessions (
    token_hash  text PRIMARY KEY,
    account_id  uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    created_at  timestamptz NOT NULL DEFAULT now(),
    expires_at  timestamptz NOT NULL
);
CREATE INDEX sessions_account_idx ON sessions(account_id);

-- Friends are the same in every app. Stored once per pair, with account_a < account_b.
CREATE TABLE friendships (
    account_a   uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    account_b   uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    created_at  timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (account_a, account_b),
    CHECK (account_a < account_b)
);
CREATE INDEX friendships_b_idx ON friendships(account_b);

CREATE TABLE friend_requests (
    id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    from_id       uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    to_id         uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    status        text NOT NULL DEFAULT 'pending'
                  CHECK (status IN ('pending', 'accepted', 'declined', 'cancelled')),
    created_at    timestamptz NOT NULL DEFAULT now(),
    responded_at  timestamptz,
    CHECK (from_id <> to_id)
);
CREATE UNIQUE INDEX friend_requests_pending_idx ON friend_requests(from_id, to_id) WHERE status = 'pending';
CREATE INDEX friend_requests_to_idx ON friend_requests(to_id, status);

-- "Block requests from this person for a day".
CREATE TABLE request_blocks (
    blocker_id  uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    blocked_id  uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    until       timestamptz NOT NULL,
    PRIMARY KEY (blocker_id, blocked_id)
);
