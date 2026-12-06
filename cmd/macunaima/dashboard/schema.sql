CREATE TABLE IF NOT EXISTS macunaima_groups (
    id bigint PRIMARY KEY CHECK (id < 0),
    title text NOT NULL,
    spam_enabled boolean NOT NULL DEFAULT false,
    inspect_links boolean NOT NULL DEFAULT false,
    captcha_enabled boolean NOT NULL DEFAULT false,
    warning_limit smallint NOT NULL DEFAULT 3 CHECK (warning_limit BETWEEN 1 AND 10)
);

CREATE TABLE IF NOT EXISTS macunaima_group_events (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    group_id bigint NOT NULL REFERENCES macunaima_groups (id),
    kind text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS macunaima_group_events_recent
    ON macunaima_group_events (group_id, id DESC);

ALTER TABLE macunaima_groups
    ADD COLUMN IF NOT EXISTS nudity_enabled boolean NOT NULL DEFAULT false,
    ADD COLUMN IF NOT EXISTS media_debug_enabled boolean NOT NULL DEFAULT false,
    ADD COLUMN IF NOT EXISTS log_channel_id bigint CHECK (log_channel_id < 0);

ALTER TABLE macunaima_groups
    ADD COLUMN IF NOT EXISTS spam_action smallint NOT NULL DEFAULT 1 CHECK (spam_action BETWEEN 0 AND 4),
    ADD COLUMN IF NOT EXISTS spam_minutes integer NOT NULL DEFAULT 60 CHECK (spam_minutes BETWEEN 1 AND 525600),
    ADD COLUMN IF NOT EXISTS nudity_action smallint NOT NULL DEFAULT 1 CHECK (nudity_action BETWEEN 0 AND 4),
    ADD COLUMN IF NOT EXISTS nudity_minutes integer NOT NULL DEFAULT 60 CHECK (nudity_minutes BETWEEN 1 AND 525600);

ALTER TABLE macunaima_group_events
    ADD COLUMN IF NOT EXISTS detail text NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS message_id bigint,
    ADD COLUMN IF NOT EXISTS channel_id bigint,
    ADD COLUMN IF NOT EXISTS delivered_at timestamptz,
    ADD COLUMN IF NOT EXISTS next_attempt_at timestamptz NOT NULL DEFAULT now(),
    ADD COLUMN IF NOT EXISTS delivery_error text NOT NULL DEFAULT '';

CREATE INDEX IF NOT EXISTS macunaima_group_events_pending
    ON macunaima_group_events (next_attempt_at, id)
    WHERE channel_id IS NOT NULL AND delivered_at IS NULL;

CREATE TABLE IF NOT EXISTS macunaima_gemini_quota (
    singleton boolean PRIMARY KEY DEFAULT true CHECK (singleton),
    quota_day date NOT NULL DEFAULT '-infinity',
    requests integer NOT NULL DEFAULT 0,
    next_request_at timestamptz NOT NULL DEFAULT '-infinity'
);

INSERT INTO macunaima_gemini_quota DEFAULT VALUES ON CONFLICT DO NOTHING;

CREATE TABLE IF NOT EXISTS macunaima_welcome_captchas (
    group_id bigint NOT NULL REFERENCES macunaima_groups (id),
    user_id bigint NOT NULL,
    update_id bigint NOT NULL,
    message_id bigint NOT NULL DEFAULT 0,
    answer integer NOT NULL,
    expires_at timestamptz NOT NULL,
    restricted_until bigint NOT NULL,
    outcome text NOT NULL DEFAULT '',
    retry_at timestamptz NOT NULL DEFAULT '-infinity',
    PRIMARY KEY (group_id, user_id)
);
