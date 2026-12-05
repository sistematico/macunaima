package main

import (
	"context"
	_ "embed"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed dashboard/schema.sql
var dashboardSchema string

type groupSettings struct {
	SpamEnabled    bool
	InspectLinks   bool
	CaptchaEnabled bool
	WarningLimit   int
}

type dashboardGroup struct {
	ID    int64
	Title string
	groupSettings
}

type dashboardGroups struct {
	Total      int64
	Configured int64
	Groups     []dashboardGroup
}

type groupEvent struct {
	Kind      string
	CreatedAt time.Time
}

type dashboardStore struct {
	db *pgxpool.Pool
}

func (s dashboardStore) list(ctx context.Context, search string) (dashboardGroups, error) {
	var result dashboardGroups
	if err := s.db.QueryRow(ctx, `
		SELECT count(*), count(*) FILTER (WHERE spam_enabled)
		FROM macunaima_groups`).Scan(&result.Total, &result.Configured); err != nil {
		return result, err
	}

	rows, err := s.db.Query(ctx, `
		SELECT id, title, spam_enabled FROM macunaima_groups
		WHERE strpos(lower(title), lower($1)) > 0 OR strpos(id::text, $1) > 0
		ORDER BY lower(title), id`, search)
	if err != nil {
		return result, err
	}
	result.Groups, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (dashboardGroup, error) {
		var group dashboardGroup
		err := row.Scan(&group.ID, &group.Title, &group.SpamEnabled)
		return group, err
	})
	return result, err
}

func (s dashboardStore) register(ctx context.Context, group dashboardGroup) error {
	_, err := s.db.Exec(ctx, `
		WITH registered AS (
			INSERT INTO macunaima_groups (id, title) VALUES ($1, $2)
			ON CONFLICT (id) DO NOTHING RETURNING id
		)
		INSERT INTO macunaima_group_events (group_id, kind)
		SELECT id, 'registered' FROM registered`, group.ID, group.Title)
	return err
}

func (s dashboardStore) group(ctx context.Context, id int64) (dashboardGroup, []groupEvent, error) {
	var group dashboardGroup
	err := s.db.QueryRow(ctx, `
		SELECT id, title, spam_enabled, inspect_links, captcha_enabled, warning_limit
		FROM macunaima_groups WHERE id = $1`, id).
		Scan(&group.ID, &group.Title, &group.SpamEnabled, &group.InspectLinks, &group.CaptchaEnabled, &group.WarningLimit)
	if err != nil {
		return group, nil, err
	}

	rows, err := s.db.Query(ctx, `
		SELECT kind, created_at FROM macunaima_group_events
		WHERE group_id = $1 ORDER BY id DESC LIMIT 20`, id)
	if err != nil {
		return group, nil, err
	}
	events, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (groupEvent, error) {
		var event groupEvent
		err := row.Scan(&event.Kind, &event.CreatedAt)
		return event, err
	})
	return group, events, err
}

func (s dashboardStore) save(ctx context.Context, id int64, settings groupSettings) error {
	_, err := s.db.Exec(ctx, `
		WITH updated AS (
			UPDATE macunaima_groups
			SET spam_enabled = $2, inspect_links = $3, captcha_enabled = $4, warning_limit = $5
			WHERE id = $1
			  AND (spam_enabled, inspect_links, captcha_enabled, warning_limit)
			      IS DISTINCT FROM ($2::boolean, $3::boolean, $4::boolean, $5::smallint)
			RETURNING id
		)
		INSERT INTO macunaima_group_events (group_id, kind)
		SELECT id, 'settings' FROM updated`, id, settings.SpamEnabled, settings.InspectLinks, settings.CaptchaEnabled, settings.WarningLimit)
	return err
}
