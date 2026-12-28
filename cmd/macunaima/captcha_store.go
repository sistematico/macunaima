package main

import (
	"context"

	"github.com/jackc/pgx/v5"
)

const captchaColumns = `c.group_id, c.user_id, c.update_id, c.message_id, c.answer, c.expires_at, c.restricted_until, c.outcome, c.reentry_minutes, c.user_name`

func scanCaptcha(row pgx.Row) (welcomeCaptcha, error) {
	var c welcomeCaptcha
	err := row.Scan(&c.GroupID, &c.UserID, &c.UpdateID, &c.MessageID, &c.Answer, &c.ExpiresAt, &c.RestrictedUntil, &c.Outcome, &c.ReentryMinutes, &c.UserName)
	return c, err
}

func (s dashboardStore) captcha(ctx context.Context, groupID, userID int64) (welcomeCaptcha, error) {
	return scanCaptcha(s.db.QueryRow(ctx, `SELECT `+captchaColumns+`
		FROM macunaima_welcome_captchas c WHERE c.group_id = $1 AND c.user_id = $2`, groupID, userID))
}

func (s dashboardStore) dueCaptchas(ctx context.Context) ([]welcomeCaptcha, error) {
	rows, err := s.db.Query(ctx, `
		SELECT `+captchaColumns+`
		FROM macunaima_welcome_captchas c JOIN macunaima_groups g ON g.id = c.group_id
		WHERE c.retry_at <= now() AND (c.expires_at <= now() OR c.outcome <> '' OR c.message_id = 0
			OR NOT g.captcha_enabled OR g.log_channel_id IS NULL)
		ORDER BY c.expires_at LIMIT 10`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (welcomeCaptcha, error) { return scanCaptcha(row) })
}

func (s dashboardStore) saveCaptcha(ctx context.Context, c welcomeCaptcha) error {
	_, err := s.db.Exec(ctx, `
		INSERT INTO macunaima_welcome_captchas (group_id, user_id, update_id, answer, expires_at, restricted_until, reentry_minutes, user_name)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		ON CONFLICT (group_id, user_id) DO UPDATE
		SET update_id = EXCLUDED.update_id, answer = EXCLUDED.answer, expires_at = EXCLUDED.expires_at,
		    restricted_until = EXCLUDED.restricted_until, reentry_minutes = EXCLUDED.reentry_minutes, user_name = EXCLUDED.user_name,
		    message_id = 0, outcome = '', retry_at = '-infinity'`,
		c.GroupID, c.UserID, c.UpdateID, c.Answer, c.ExpiresAt, c.RestrictedUntil, c.ReentryMinutes, c.UserName)
	return err
}

func (s dashboardStore) setCaptchaMessage(ctx context.Context, c welcomeCaptcha, messageID int64) error {
	_, err := s.db.Exec(ctx, `
		UPDATE macunaima_welcome_captchas SET message_id = $4
		WHERE group_id = $1 AND user_id = $2 AND update_id = $3`, c.GroupID, c.UserID, c.UpdateID, messageID)
	return err
}

func (s dashboardStore) setCaptchaOutcome(ctx context.Context, c welcomeCaptcha) error {
	_, err := s.db.Exec(ctx, `
		UPDATE macunaima_welcome_captchas SET outcome = $4
		WHERE group_id = $1 AND user_id = $2 AND update_id = $3`, c.GroupID, c.UserID, c.UpdateID, c.Outcome)
	return err
}

func (s dashboardStore) retryCaptcha(ctx context.Context, c welcomeCaptcha) error {
	_, err := s.db.Exec(ctx, `
		UPDATE macunaima_welcome_captchas SET retry_at = now() + interval '30 seconds'
		WHERE group_id = $1 AND user_id = $2 AND update_id = $3`, c.GroupID, c.UserID, c.UpdateID)
	return err
}

func (s dashboardStore) deleteCaptcha(ctx context.Context, c welcomeCaptcha) error {
	_, err := s.db.Exec(ctx, `
		DELETE FROM macunaima_welcome_captchas
		WHERE group_id = $1 AND user_id = $2 AND update_id = $3`, c.GroupID, c.UserID, c.UpdateID)
	return err
}

// setCaptchaTimeout altera só o prazo do captcha e registra a mudança na auditoria do grupo.
func (s dashboardStore) setCaptchaTimeout(ctx context.Context, groupID int64, minutes int, detail string) error {
	_, err := s.db.Exec(ctx, `
		WITH updated AS (
			UPDATE macunaima_groups SET captcha_timeout_minutes = $2
			WHERE id = $1 AND captcha_timeout_minutes <> $2
			RETURNING id, log_channel_id
		)
		INSERT INTO macunaima_group_events (group_id, kind, detail, channel_id)
		SELECT id, 'settings', $3, log_channel_id FROM updated`, groupID, minutes, detail)
	return err
}
