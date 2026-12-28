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
    ADD COLUMN IF NOT EXISTS avatar_limit integer NOT NULL DEFAULT 0 CHECK (avatar_limit BETWEEN 0 AND 100),
    ADD COLUMN IF NOT EXISTS avatar_day date,
    ADD COLUMN IF NOT EXISTS avatar_photos text[] NOT NULL DEFAULT '{}',
    ADD COLUMN IF NOT EXISTS nudity_enabled boolean NOT NULL DEFAULT false,
    ADD COLUMN IF NOT EXISTS media_debug_enabled boolean NOT NULL DEFAULT false,
    ADD COLUMN IF NOT EXISTS log_channel_id bigint CHECK (log_channel_id < 0);

ALTER TABLE macunaima_groups
    ALTER COLUMN log_channel_id SET DEFAULT -1003828517680;

UPDATE macunaima_groups
SET log_channel_id = DEFAULT
WHERE log_channel_id IS NULL;

ALTER TABLE macunaima_groups
    ALTER COLUMN log_channel_id SET NOT NULL;

ALTER TABLE macunaima_groups
    ADD COLUMN IF NOT EXISTS spam_action smallint NOT NULL DEFAULT 1 CHECK (spam_action BETWEEN 0 AND 4),
    ADD COLUMN IF NOT EXISTS spam_minutes integer NOT NULL DEFAULT 60 CHECK (spam_minutes BETWEEN 1 AND 525600),
    ADD COLUMN IF NOT EXISTS nudity_action smallint NOT NULL DEFAULT 1 CHECK (nudity_action BETWEEN 0 AND 4),
    ADD COLUMN IF NOT EXISTS nudity_minutes integer NOT NULL DEFAULT 60 CHECK (nudity_minutes BETWEEN 1 AND 525600);

ALTER TABLE macunaima_group_events
    ADD COLUMN IF NOT EXISTS detail text NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS affected_author text NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS removed_content text NOT NULL DEFAULT '',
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

ALTER TABLE macunaima_gemini_quota
    ADD COLUMN IF NOT EXISTS role_after timestamptz NOT NULL DEFAULT '-infinity',
    ADD COLUMN IF NOT EXISTS role_requests integer NOT NULL DEFAULT 0;

CREATE TABLE IF NOT EXISTS macunaima_role_agenda (
    city text NOT NULL,
    uf text NOT NULL,
    day date NOT NULL,
    events jsonb NOT NULL,
    checked_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (city, uf)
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

ALTER TABLE macunaima_groups
    ADD COLUMN IF NOT EXISTS captcha_timeout_minutes integer NOT NULL DEFAULT 5,
    ADD COLUMN IF NOT EXISTS captcha_choices integer NOT NULL DEFAULT 4 CHECK (captcha_choices BETWEEN 2 AND 6),
    ADD COLUMN IF NOT EXISTS captcha_reentry_minutes integer NOT NULL DEFAULT 1 CHECK (captcha_reentry_minutes BETWEEN 1 AND 1440),
    ADD COLUMN IF NOT EXISTS captcha_mode text NOT NULL DEFAULT 'math',
    ADD COLUMN IF NOT EXISTS captcha_questions jsonb NOT NULL DEFAULT '[]' CHECK (
        jsonb_typeof(captcha_questions) = 'array' AND jsonb_array_length(captcha_questions) <= 10
    );

ALTER TABLE macunaima_groups DROP CONSTRAINT IF EXISTS macunaima_groups_captcha_mode_check;

DO $$
BEGIN
    ALTER TABLE macunaima_groups ADD CONSTRAINT macunaima_groups_captcha_modes
        CHECK (captcha_mode IN ('math', 'code', 'custom', 'grid', 'frequency', 'mixed'));
EXCEPTION WHEN duplicate_object THEN NULL;
END $$;

-- O prazo do captcha passou de 30 minutos para até 24 horas.
ALTER TABLE macunaima_groups DROP CONSTRAINT IF EXISTS macunaima_groups_captcha_timeout_minutes_check;

DO $$
BEGIN
    ALTER TABLE macunaima_groups ADD CONSTRAINT macunaima_groups_captcha_timeout_range
        CHECK (captcha_timeout_minutes BETWEEN 1 AND 1440);
EXCEPTION WHEN duplicate_object THEN NULL;
END $$;

ALTER TABLE macunaima_welcome_captchas
    ADD COLUMN IF NOT EXISTS reentry_minutes integer NOT NULL DEFAULT 1 CHECK (reentry_minutes BETWEEN 1 AND 1440);

ALTER TABLE macunaima_groups
    ADD COLUMN IF NOT EXISTS spam_duration_unit text NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS nudity_duration_unit text NOT NULL DEFAULT '';

-- Nome do membro para a auditoria. Fica vazio em registros antigos.
ALTER TABLE macunaima_welcome_captchas ADD COLUMN IF NOT EXISTS user_name text NOT NULL DEFAULT '';

CREATE TABLE IF NOT EXISTS macunaima_ban_groups (
    group_id bigint PRIMARY KEY,
    eligible boolean NOT NULL
);

CREATE TABLE IF NOT EXISTS macunaima_bans (
    group_id bigint NOT NULL REFERENCES macunaima_groups (id),
    user_id bigint NOT NULL,
    reason text NOT NULL,
    until_date bigint NOT NULL,
    is_global boolean NOT NULL DEFAULT false,
    PRIMARY KEY (group_id, user_id)
);

ALTER TABLE macunaima_bans ADD COLUMN IF NOT EXISTS user_name text NOT NULL DEFAULT '';

CREATE INDEX IF NOT EXISTS macunaima_bans_user ON macunaima_bans (user_id);

CREATE TABLE IF NOT EXISTS macunaima_ban_sync (
    group_id bigint NOT NULL,
    user_id bigint NOT NULL,
    desired_until bigint NOT NULL DEFAULT -1,
    applied_until bigint NOT NULL DEFAULT -1,
    previous_until bigint NOT NULL DEFAULT -1,
    pending_until bigint,
    retry_at timestamptz NOT NULL DEFAULT '-infinity',
    error text NOT NULL DEFAULT '',
    PRIMARY KEY (group_id, user_id)
);

CREATE OR REPLACE VIEW macunaima_ban_targets AS
    SELECT id AS group_id FROM macunaima_groups g WHERE NOT EXISTS (
        SELECT 1 FROM macunaima_ban_groups k WHERE k.group_id = g.id
    )
    UNION ALL
    SELECT group_id FROM macunaima_ban_groups WHERE eligible;

CREATE OR REPLACE VIEW macunaima_ban_desired AS
    SELECT group_id, user_id,
           COALESCE(NULLIF(max(CASE WHEN until_date = 0 THEN 9223372036854775807 ELSE until_date END),
                           9223372036854775807), 0) AS until_date
    FROM (
        SELECT t.group_id, b.user_id, b.until_date
        FROM macunaima_bans b CROSS JOIN macunaima_ban_targets t WHERE b.is_global
        UNION ALL
        SELECT b.group_id, b.user_id, b.until_date FROM macunaima_bans b
        WHERE NOT b.is_global
    ) rules
    WHERE until_date = 0 OR until_date > extract(epoch FROM now())
    GROUP BY group_id, user_id;

CREATE OR REPLACE VIEW macunaima_ban_pending AS
    SELECT COALESCE(d.group_id, s.group_id) AS group_id, COALESCE(d.user_id, s.user_id) AS user_id,
           s.retry_at, COALESCE(g.eligible, true) AS eligible,
           CASE WHEN g.eligible = false THEN 'O bot precisa de permissão para banir neste grupo'
                ELSE COALESCE(s.error, '') END AS error
    FROM macunaima_ban_desired d FULL JOIN macunaima_ban_sync s USING (group_id, user_id)
    LEFT JOIN macunaima_ban_groups g ON g.group_id = COALESCE(d.group_id, s.group_id)
    WHERE COALESCE(d.until_date, -1) <> COALESCE(s.desired_until, -1) OR s.pending_until IS NOT NULL;

-- Um registro por aviso, para que cada um possa ser removido pelo Telegram ou pelo painel.
CREATE TABLE IF NOT EXISTS macunaima_member_warnings (
    id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    group_id bigint NOT NULL REFERENCES macunaima_groups (id),
    user_id bigint NOT NULL,
    user_name text NOT NULL DEFAULT '',
    reason text NOT NULL,
    message_id bigint NOT NULL,
    notice_message_id bigint NOT NULL DEFAULT 0,
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS macunaima_member_warnings_user
    ON macunaima_member_warnings (group_id, user_id, id);

ALTER TABLE macunaima_groups ADD COLUMN IF NOT EXISTS username text NOT NULL DEFAULT '';

-- A username can be reassigned before both groups send another update.
CREATE OR REPLACE VIEW macunaima_dashboard_groups AS
SELECT id, title, spam_enabled, nudity_enabled, warning_limit,
       CASE WHEN username <> '' AND count(*) OVER (PARTITION BY username) = 1
            THEN username ELSE id::text END AS group_key
FROM macunaima_groups;

ALTER TABLE macunaima_groups ADD COLUMN IF NOT EXISTS rules text NOT NULL DEFAULT '' CHECK (char_length(rules) <= 4096);
ALTER TABLE macunaima_groups ADD COLUMN IF NOT EXISTS welcome jsonb NOT NULL DEFAULT '{}';

CREATE TABLE IF NOT EXISTS macunaima_welcome_deletions (
    group_id bigint NOT NULL REFERENCES macunaima_groups (id) ON DELETE CASCADE,
    message_id bigint NOT NULL,
    delete_at timestamptz NOT NULL,
    attempts integer NOT NULL DEFAULT 0,
    expires_at timestamptz NOT NULL DEFAULT now() + interval '48 hours',
    PRIMARY KEY (group_id, message_id)
);
CREATE INDEX IF NOT EXISTS macunaima_welcome_due ON macunaima_welcome_deletions (delete_at);

CREATE TABLE IF NOT EXISTS macunaima_discovered_groups (
    group_id bigint PRIMARY KEY CHECK (group_id < 0),
    title text NOT NULL DEFAULT '',
    bot_status text NOT NULL DEFAULT '',
    last_seen timestamptz,
    check_after timestamptz NOT NULL DEFAULT '-infinity'
);

INSERT INTO macunaima_discovered_groups (group_id)
SELECT group_id FROM macunaima_ban_groups WHERE group_id < 0
ON CONFLICT DO NOTHING;

CREATE OR REPLACE VIEW macunaima_unregistered_groups AS
    SELECT d.* FROM macunaima_discovered_groups d
    WHERE NOT EXISTS (SELECT FROM macunaima_groups g WHERE g.id = d.group_id);
