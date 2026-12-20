CREATE TABLE IF NOT EXISTS users (
    id               BIGSERIAL PRIMARY KEY,
    email            TEXT NOT NULL UNIQUE,
    password_hash    TEXT NOT NULL,
    ntfy_topic       TEXT NOT NULL DEFAULT '',
    telegram_chat_id TEXT NOT NULL DEFAULT '',
    created_at       TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS user_sessions (
    token_hash  TEXT PRIMARY KEY,
    user_id     BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    expires_at  TIMESTAMPTZ NOT NULL,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_user_sessions_expires ON user_sessions(expires_at);

CREATE TABLE IF NOT EXISTS extension_tokens (
    id           BIGSERIAL PRIMARY KEY,
    user_id      BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    name         TEXT NOT NULL,
    token_hash   TEXT NOT NULL UNIQUE,
    last_seen_at TIMESTAMPTZ,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_extension_tokens_user ON extension_tokens(user_id);

CREATE TABLE IF NOT EXISTS watch_rules (
    id               BIGSERIAL PRIMARY KEY,
    user_id          BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    organization_ids INTEGER[] NOT NULL,
    category         TEXT NOT NULL,
    exam_types       TEXT[] NOT NULL,
    start_date       TEXT NOT NULL,
    end_date         TEXT NOT NULL,
    earliest_hour    INTEGER NOT NULL DEFAULT 6,
    latest_hour      INTEGER NOT NULL DEFAULT 21,
    booking_mode     TEXT NOT NULL DEFAULT 'assist',
    active           BOOLEAN NOT NULL DEFAULT TRUE,
    created_at       TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at       TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_watch_rules_active_cat ON watch_rules(active, category);
CREATE INDEX IF NOT EXISTS idx_watch_rules_user ON watch_rules(user_id);

CREATE TABLE IF NOT EXISTS booking_claims (
    id               BIGSERIAL PRIMARY KEY,
    slot_key         TEXT NOT NULL,
    user_id          BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    watch_rule_id    BIGINT NOT NULL REFERENCES watch_rules(id) ON DELETE CASCADE,
    organization_id  INTEGER NOT NULL,
    word_name        TEXT NOT NULL,
    category         TEXT NOT NULL,
    exam_type        TEXT NOT NULL,
    slot_datetime    TIMESTAMPTZ NOT NULL,
    booking_mode     TEXT NOT NULL,
    status           TEXT NOT NULL DEFAULT 'dispatched',
    reservation_id   TEXT NOT NULL DEFAULT '',
    detail           TEXT NOT NULL DEFAULT '',
    created_at       TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at       TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_booking_claims_user ON booking_claims(user_id, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_booking_claims_slot ON booking_claims(slot_key, created_at DESC);
