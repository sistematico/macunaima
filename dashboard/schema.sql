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
