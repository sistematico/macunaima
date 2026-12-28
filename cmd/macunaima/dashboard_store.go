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

const defaultLogChannelID int64 = -1003828517680

type groupSettings struct {
	Rules             string
	Welcome           welcomeSettings
	AvatarLimit       int
	SpamEnabled       bool
	InspectLinks      bool
	NudityEnabled     bool
	MediaDebugEnabled bool
	LogChannelID      int64
	CaptchaEnabled    bool
	Captcha           captchaSettings
	WarningLimit      int
	SpamPunishment    punishment
	NudityPunishment  punishment
}

type dashboardGroup struct {
	ID       int64
	Title    string
	Username string
	Key      string
	groupSettings
}

type dashboardGroups struct {
	Total      int64
	Configured int64
	Groups     []dashboardGroup
}

type groupEvent struct {
	GroupTitle     string
	AffectedAuthor string
	RemovedContent string
	Kind           string
	Detail         string
	MessageID      int64
	ChannelID      int64
	Delivered      bool
	DeliveryError  string
	CreatedAt      time.Time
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
		SELECT id, title, group_key, spam_enabled, nudity_enabled FROM macunaima_dashboard_groups
		WHERE strpos(lower(title), lower($1)) > 0 OR strpos(id::text, $1) > 0
		ORDER BY lower(title), id`, search)
	if err != nil {
		return result, err
	}
	result.Groups, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (dashboardGroup, error) {
		var group dashboardGroup
		err := row.Scan(&group.ID, &group.Title, &group.Key, &group.SpamEnabled, &group.NudityEnabled)
		return group, err
	})
	return result, err
}

func (s dashboardStore) register(ctx context.Context, group dashboardGroup) error {
	_, err := s.db.Exec(ctx, `
		WITH refreshed AS (
            UPDATE macunaima_groups SET username = $3 WHERE id = $1
        ), registered AS (
			INSERT INTO macunaima_groups (id, title, username) VALUES ($1, $2, $3)
			ON CONFLICT (id) DO NOTHING RETURNING id, log_channel_id
		)
		INSERT INTO macunaima_group_events (group_id, kind, channel_id)
		SELECT id, 'registered', log_channel_id FROM registered`, group.ID, group.Title, group.Username)
	return err
}

func (s dashboardStore) settings(ctx context.Context, id int64) (dashboardGroup, error) {
	var group dashboardGroup
	err := s.db.QueryRow(ctx, `
		SELECT id, title, username, spam_enabled, inspect_links, nudity_enabled, log_channel_id,
		       captcha_enabled, warning_limit, spam_action, spam_minutes, nudity_action, nudity_minutes,
		       media_debug_enabled, spam_duration_unit, nudity_duration_unit,
		       captcha_timeout_minutes, captcha_choices, captcha_reentry_minutes, captcha_mode, captcha_questions, avatar_limit, welcome, rules
		FROM macunaima_groups WHERE id = $1`, id).
		Scan(&group.ID, &group.Title, &group.Username, &group.SpamEnabled, &group.InspectLinks, &group.NudityEnabled,
			&group.LogChannelID, &group.CaptchaEnabled, &group.WarningLimit, &group.SpamPunishment.Action,
			&group.SpamPunishment.Minutes, &group.NudityPunishment.Action, &group.NudityPunishment.Minutes,
			&group.MediaDebugEnabled, &group.SpamPunishment.Unit, &group.NudityPunishment.Unit,
			&group.Captcha.TimeoutMinutes, &group.Captcha.Choices, &group.Captcha.ReentryMinutes,
			&group.Captcha.Mode, &group.Captcha.Questions, &group.AvatarLimit, &group.Welcome, &group.Rules)
	return group, err
}

func (s dashboardStore) save(ctx context.Context, id int64, settings groupSettings) error {
	questions := settings.Captcha.Questions
	if questions == nil {
		questions = []captchaQuestion{}
	}
	_, err := s.db.Exec(ctx, `
		WITH previous AS (
			SELECT id, log_channel_id, rules FROM macunaima_groups WHERE id = $1 FOR UPDATE
		), updated AS (
			UPDATE macunaima_groups AS g
			SET spam_enabled = $2, inspect_links = $3, captcha_enabled = $4, warning_limit = $5,
			    nudity_enabled = $6, log_channel_id = $7,
			    spam_action = $8, spam_minutes = $9, nudity_action = $10, nudity_minutes = $11,
			    media_debug_enabled = $12, spam_duration_unit = $13, nudity_duration_unit = $14,
			    captcha_timeout_minutes = $15, captcha_choices = $16, captcha_reentry_minutes = $17,
			    captcha_mode = $18, captcha_questions = $19, avatar_limit = $20, welcome = $21, rules = $22
			FROM previous
			WHERE g.id = previous.id
			  AND (g.spam_enabled, g.inspect_links, g.captcha_enabled, g.warning_limit, g.nudity_enabled, g.log_channel_id,
			       g.spam_action, g.spam_minutes, g.nudity_action, g.nudity_minutes, g.media_debug_enabled,
			       g.spam_duration_unit, g.nudity_duration_unit,
			       g.captcha_timeout_minutes, g.captcha_choices, g.captcha_reentry_minutes, g.captcha_mode, g.captcha_questions, g.avatar_limit, g.welcome, g.rules)
			      IS DISTINCT FROM ($2::boolean, $3::boolean, $4::boolean, $5::smallint,
			                        $6::boolean, $7::bigint, $8::smallint, $9::integer,
			                        $10::smallint, $11::integer, $12::boolean, $13::text, $14::text,
			                        $15::integer, $16::integer, $17::integer, $18::text, $19::jsonb, $20::integer, $21::jsonb, $22::text)
			RETURNING g.id, previous.log_channel_id AS old_channel, g.log_channel_id AS new_channel, previous.rules IS DISTINCT FROM g.rules AS rules_changed
		), queued AS (
			UPDATE macunaima_group_events e
			SET channel_id = updated.new_channel
			FROM updated
			WHERE e.group_id = updated.id AND e.channel_id IS NULL AND updated.new_channel <> updated.old_channel
		)
		INSERT INTO macunaima_group_events (group_id, kind, channel_id, detail)
		SELECT id, 'settings', new_channel, CASE WHEN NOT rules_changed THEN ''
		       WHEN $22 = '' THEN 'Regras do grupo removidas.' ELSE 'Regras do grupo atualizadas.' END FROM updated`,
		id, settings.SpamEnabled, settings.InspectLinks, settings.CaptchaEnabled, settings.WarningLimit,
		settings.NudityEnabled, settings.LogChannelID, settings.SpamPunishment.Action, settings.SpamPunishment.Minutes,
		settings.NudityPunishment.Action, settings.NudityPunishment.Minutes, settings.MediaDebugEnabled,
		settings.SpamPunishment.Unit, settings.NudityPunishment.Unit,
		settings.Captcha.TimeoutMinutes, settings.Captcha.Choices, settings.Captcha.ReentryMinutes,
		settings.Captcha.Mode, questions, settings.AvatarLimit, settings.Welcome, settings.Rules)
	return err
}

func (s dashboardStore) groupRoute(ctx context.Context, reference string) (int64, string, error) {
	var id int64
	var key string
	err := s.db.QueryRow(ctx, `
        SELECT id, group_key FROM macunaima_dashboard_groups
        WHERE group_key = lower($1) OR id::text = $1`, reference).Scan(&id, &key)
	return id, key, err
}
