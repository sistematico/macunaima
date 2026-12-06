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
	SpamEnabled       bool
	InspectLinks      bool
	NudityEnabled     bool
	MediaDebugEnabled bool
	LogChannelID      int64
	CaptchaEnabled    bool
	WarningLimit      int
	SpamPunishment    punishment
	NudityPunishment  punishment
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
	Kind          string
	Detail        string
	MessageID     int64
	ChannelID     int64
	Delivered     bool
	DeliveryError string
	CreatedAt     time.Time
}

type dashboardStore struct {
	db *pgxpool.Pool
}

func (s dashboardStore) list(ctx context.Context, search string) (dashboardGroups, error) {
	var result dashboardGroups
	if err := s.db.QueryRow(ctx, `
		SELECT count(*), count(*) FILTER (WHERE spam_enabled AND log_channel_id IS NOT NULL)
		FROM macunaima_groups`).Scan(&result.Total, &result.Configured); err != nil {
		return result, err
	}

	rows, err := s.db.Query(ctx, `
		SELECT id, title, spam_enabled AND log_channel_id IS NOT NULL,
		       nudity_enabled AND log_channel_id IS NOT NULL FROM macunaima_groups
		WHERE strpos(lower(title), lower($1)) > 0 OR strpos(id::text, $1) > 0
		ORDER BY lower(title), id`, search)
	if err != nil {
		return result, err
	}
	result.Groups, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (dashboardGroup, error) {
		var group dashboardGroup
		err := row.Scan(&group.ID, &group.Title, &group.SpamEnabled, &group.NudityEnabled)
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

func (s dashboardStore) settings(ctx context.Context, id int64) (dashboardGroup, error) {
	var group dashboardGroup
	err := s.db.QueryRow(ctx, `
		SELECT id, title, spam_enabled, inspect_links, nudity_enabled, COALESCE(log_channel_id, 0),
		       captcha_enabled, warning_limit, spam_action, spam_minutes, nudity_action, nudity_minutes,
		       media_debug_enabled, spam_duration_unit, nudity_duration_unit
		FROM macunaima_groups WHERE id = $1`, id).
		Scan(&group.ID, &group.Title, &group.SpamEnabled, &group.InspectLinks, &group.NudityEnabled,
			&group.LogChannelID, &group.CaptchaEnabled, &group.WarningLimit, &group.SpamPunishment.Action,
			&group.SpamPunishment.Minutes, &group.NudityPunishment.Action, &group.NudityPunishment.Minutes,
			&group.MediaDebugEnabled, &group.SpamPunishment.Unit, &group.NudityPunishment.Unit)
	return group, err
}

func (s dashboardStore) group(ctx context.Context, id int64) (dashboardGroup, []groupEvent, error) {
	group, err := s.settings(ctx, id)
	if err != nil {
		return group, nil, err
	}

	rows, err := s.db.Query(ctx, `
		SELECT kind, detail, COALESCE(message_id, 0), COALESCE(channel_id, 0),
		       delivered_at IS NOT NULL, delivery_error, created_at FROM macunaima_group_events
		WHERE group_id = $1 ORDER BY id DESC LIMIT 20`, id)
	if err != nil {
		return group, nil, err
	}
	events, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (groupEvent, error) {
		var event groupEvent
		err := row.Scan(&event.Kind, &event.Detail, &event.MessageID, &event.ChannelID,
			&event.Delivered, &event.DeliveryError, &event.CreatedAt)
		return event, err
	})
	return group, events, err
}

func (s dashboardStore) save(ctx context.Context, id int64, settings groupSettings) error {
	_, err := s.db.Exec(ctx, `
		WITH previous AS (
			SELECT id, log_channel_id FROM macunaima_groups WHERE id = $1 FOR UPDATE
		), updated AS (
			UPDATE macunaima_groups AS g
			SET spam_enabled = $2, inspect_links = $3, captcha_enabled = $4, warning_limit = $5,
			    nudity_enabled = $6, log_channel_id = NULLIF($7::bigint, 0),
			    spam_action = $8, spam_minutes = $9, nudity_action = $10, nudity_minutes = $11,
			    media_debug_enabled = $12, spam_duration_unit = $13, nudity_duration_unit = $14
			FROM previous
			WHERE g.id = previous.id
			  AND (g.spam_enabled, g.inspect_links, g.captcha_enabled, g.warning_limit, g.nudity_enabled, g.log_channel_id,
			       g.spam_action, g.spam_minutes, g.nudity_action, g.nudity_minutes, g.media_debug_enabled,
			       g.spam_duration_unit, g.nudity_duration_unit)
			      IS DISTINCT FROM ($2::boolean, $3::boolean, $4::boolean, $5::smallint,
			                        $6::boolean, NULLIF($7::bigint, 0), $8::smallint, $9::integer,
			                        $10::smallint, $11::integer, $12::boolean, $13::text, $14::text)
			RETURNING g.id, previous.log_channel_id AS old_channel, g.log_channel_id AS new_channel
		), queued AS (
			UPDATE macunaima_group_events e
			SET channel_id = updated.new_channel
			FROM updated
			WHERE e.group_id = updated.id AND e.channel_id IS NULL AND updated.new_channel IS NOT NULL
		)
		INSERT INTO macunaima_group_events (group_id, kind, channel_id)
		SELECT id, 'settings', COALESCE(new_channel, old_channel) FROM updated`,
		id, settings.SpamEnabled, settings.InspectLinks, settings.CaptchaEnabled, settings.WarningLimit,
		settings.NudityEnabled, settings.LogChannelID, settings.SpamPunishment.Action, settings.SpamPunishment.Minutes,
		settings.NudityPunishment.Action, settings.NudityPunishment.Minutes, settings.MediaDebugEnabled,
		settings.SpamPunishment.Unit, settings.NudityPunishment.Unit)
	return err
}
