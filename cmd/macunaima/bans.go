package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	noBan          int64 = -1
	minBanSyncLead       = 45 * time.Second
)

func (m moderator) withBanUser(ctx context.Context, userID int64, run func(*pgxpool.Conn) error) error {
	conn, err := m.store.db.Acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	// O bloqueio cobre tanto o registro da tentativa quanto a chamada ao Telegram.
	defer func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		if _, err := conn.Exec(cleanup, "SELECT pg_advisory_unlock($1)", userID); err != nil {
			_ = conn.Hijack().Close(cleanup)
		}
	}()
	if _, err := conn.Exec(ctx, "SELECT pg_advisory_lock($1)", userID); err != nil {
		return err
	}
	return run(conn)
}

func saveLocalBan(ctx context.Context, conn *pgxpool.Conn, groupID, userID, until int64, reason, userName string) error {
	_, err := conn.Exec(ctx, `
		INSERT INTO macunaima_bans (group_id, user_id, until_date, reason, user_name) VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (group_id, user_id) DO UPDATE
		SET until_date = EXCLUDED.until_date, reason = EXCLUDED.reason, user_name = EXCLUDED.user_name,
		    is_global = macunaima_bans.is_global AND
		        (macunaima_bans.until_date = 0 OR macunaima_bans.until_date > extract(epoch FROM now()))
		WHERE macunaima_bans.until_date <> 0 AND
		      (EXCLUDED.until_date = 0 OR EXCLUDED.until_date > macunaima_bans.until_date)`,
		groupID, userID, until, reason, userName)
	return err
}

const trackBanGroupSQL = `
		WITH changed AS (
			INSERT INTO macunaima_ban_groups (group_id, eligible) VALUES ($1, $2)
			ON CONFLICT (group_id) DO UPDATE SET eligible = EXCLUDED.eligible
			WHERE macunaima_ban_groups.eligible <> EXCLUDED.eligible
			RETURNING group_id, eligible
		)
		UPDATE macunaima_ban_sync SET desired_until = -2, retry_at = '-infinity'
		FROM changed WHERE macunaima_ban_sync.group_id = changed.group_id AND changed.eligible`

func (s dashboardStore) trackBanGroup(ctx context.Context, id int64, eligible bool) error {
	_, err := s.db.Exec(ctx, trackBanGroupSQL, id, eligible)
	return err
}

func (m moderator) discoverBanGroup(parent context.Context, groupID int64) {
	ctx, cancel := context.WithTimeout(parent, 5*time.Second)
	defer cancel()
	var known bool
	err := m.store.db.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM macunaima_ban_groups WHERE group_id = $1)`, groupID).Scan(&known)
	if err != nil || known {
		return
	}
	bot, err := m.chatMember(ctx, groupID, m.bot.ID)
	if err != nil {
		return
	}
	_, err = m.store.db.Exec(ctx, `
		INSERT INTO macunaima_ban_groups (group_id, eligible) VALUES ($1, $2)
		ON CONFLICT (group_id) DO NOTHING`, groupID, bot.canBan())
	if err != nil && ctx.Err() == nil {
		log.Printf("grupo=%d falha ao registrar permissões de banimento", groupID)
	}
}

type banSyncState struct {
	desired, applied, previous int64
	pending                    *int64
}

func strongerBan(first, second int64) int64 {
	if first == 0 || second == 0 {
		return 0
	}
	return max(first, second)
}

// syncBan é executado com o bloqueio do usuário. Um registro preparado permite
// confirmar uma tentativa mesmo que a resposta do Telegram tenha sido perdida.
func (m moderator) syncBan(ctx context.Context, conn *pgxpool.Conn, groupID, userID int64, author *telegramMember) (err error) {
	var desired int64
	var state banSyncState
	var eligibility *bool
	err = conn.QueryRow(ctx, `
		SELECT COALESCE(d.until_date, -1), COALESCE(s.desired_until, -1),
		       COALESCE(s.applied_until, -1), COALESCE(s.previous_until, -1), s.pending_until, g.eligible
		FROM (VALUES ($1::bigint, $2::bigint)) AS pair(group_id, user_id)
		LEFT JOIN macunaima_ban_desired d USING (group_id, user_id)
		LEFT JOIN macunaima_ban_sync s USING (group_id, user_id)
		LEFT JOIN macunaima_ban_groups g ON g.group_id = pair.group_id`, groupID, userID).
		Scan(&desired, &state.desired, &state.applied, &state.previous, &state.pending, &eligibility)
	if err != nil {
		return err
	}
	if desired == state.desired && state.pending == nil && author == nil {
		return nil
	}
	defer func() {
		if err == nil {
			return
		}
		retry, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		defer cancel()
		if _, saveErr := conn.Exec(retry, `
			INSERT INTO macunaima_ban_sync (group_id, user_id, retry_at, error)
			VALUES ($1, $2, now() + interval '1 minute', $3)
			ON CONFLICT (group_id, user_id) DO UPDATE
			SET retry_at = EXCLUDED.retry_at, error = EXCLUDED.error`, groupID, userID, err.Error()); saveErr != nil {
			log.Printf("grupo=%d usuário=%d falha ao agendar sincronização de banimento", groupID, userID)
		}
	}()

	// Uma promoção pode ter ocorrido enquanto o bot estava offline.
	if eligibility != nil && !*eligibility {
		if author == nil {
			return errors.New("o bot precisa de permissão para banir neste grupo")
		}
		bot, err := m.chatMember(ctx, groupID, m.bot.ID)
		if err != nil {
			return err
		}
		if !bot.canBan() {
			return errors.New("o bot precisa de permissão para banir neste grupo")
		}
		if _, err := conn.Exec(ctx, trackBanGroupSQL, groupID, true); err != nil {
			return err
		}
		// O grupo voltou a participar das regras globais.
		if err := conn.QueryRow(ctx, `
			SELECT until_date FROM macunaima_ban_desired WHERE group_id = $1 AND user_id = $2`,
			groupID, userID).Scan(&desired); err != nil {
			return err
		}
	}
	var member telegramMember
	if author != nil && state.pending == nil {
		member = *author
	} else {
		if eligibility == nil && author == nil {
			var chat telegramChat
			if err := m.telegram.get(ctx, m.client, m.token, "getChat", chatParams(groupID), &chat); err != nil {
				return err
			}
			if chat.Type != "supergroup" {
				return errors.New("o banimento gerenciado exige um supergrupo")
			}
			bot, err := m.chatMember(ctx, groupID, m.bot.ID)
			if err != nil {
				return err
			}
			if !bot.canBan() {
				return errors.New("o bot precisa de permissão para banir neste grupo")
			}
		}
		member, err = m.chatMember(ctx, groupID, userID)
		if err != nil {
			return err
		}
	}

	current := noBan
	if member.Status == "kicked" {
		current = member.UntilDate
	}
	owned := current != noBan && (current == state.applied || state.pending != nil && current == *state.pending)
	previous := state.previous
	if !owned {
		previous = current
	}
	now := time.Now().Unix()
	if previous > 0 && previous <= now {
		previous = noBan
	}
	target := strongerBan(desired, previous)

	applied := noBan
	var audit string
	if !member.isAdmin() {
		switch {
		case target != current && target > 0 && target-now < int64(minBanSyncLead/time.Second):
			// O Telegram interpreta um prazo abaixo de 30 segundos como permanente.
			_, err := conn.Exec(ctx, `
				INSERT INTO macunaima_ban_sync (group_id, user_id, retry_at)
				VALUES ($1, $2, to_timestamp($3::double precision))
				ON CONFLICT (group_id, user_id) DO UPDATE SET retry_at = EXCLUDED.retry_at`, groupID, userID, target)
			return err
		case target != current:
			if _, err := conn.Exec(ctx, `
				INSERT INTO macunaima_ban_sync (group_id, user_id, pending_until, previous_until)
				VALUES ($1, $2, $3, $4)
				ON CONFLICT (group_id, user_id) DO UPDATE
				SET pending_until = EXCLUDED.pending_until, previous_until = EXCLUDED.previous_until`,
				groupID, userID, target, previous); err != nil {
				return err
			}
			if err := m.setTelegramBan(ctx, groupID, userID, target); err != nil {
				return err
			}
			applied = target
			if target == noBan {
				audit = "Banimento revogado no Telegram"
			} else {
				audit = "Banimento sincronizado com o Telegram"
			}
		case owned:
			applied = current
		}
	}
	if applied == previous || member.isAdmin() {
		applied, previous = noBan, noBan
	}

	if audit != "" && author == nil {
		if _, err := conn.Exec(ctx, `
			INSERT INTO macunaima_group_events (group_id, kind, detail, channel_id)
			SELECT id, $2, $3, log_channel_id
			FROM macunaima_groups WHERE id = $1`, groupID, audit, "Usuário "+auditMember(m.auditName(member.User), userID)); err != nil {
			log.Printf("grupo=%d usuário=%d falha ao auditar sincronização de banimento", groupID, userID)
		}
	}
	if desired == noBan && applied == noBan {
		_, err := conn.Exec(ctx, "DELETE FROM macunaima_ban_sync WHERE group_id = $1 AND user_id = $2", groupID, userID)
		return err
	}
	_, err = conn.Exec(ctx, `
		INSERT INTO macunaima_ban_sync (group_id, user_id, desired_until, applied_until, previous_until)
		VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (group_id, user_id) DO UPDATE
		SET desired_until = EXCLUDED.desired_until, applied_until = EXCLUDED.applied_until,
		    previous_until = EXCLUDED.previous_until, pending_until = NULL, retry_at = '-infinity', error = ''`,
		groupID, userID, desired, applied, previous)
	return err
}

func (m moderator) setTelegramBan(ctx context.Context, groupID, userID, until int64) error {
	params := chatParams(groupID)
	params.Set("user_id", strconv.FormatInt(userID, 10))
	method := "banChatMember"
	switch {
	case until == noBan:
		method = "unbanChatMember"
		params.Set("only_if_banned", "true")
	case until > 0:
		params.Set("until_date", strconv.FormatInt(until, 10))
	}
	var applied bool
	if err := m.telegram.post(ctx, m.client, m.token, method, params, &applied); err != nil {
		return err
	}
	if !applied {
		return fmt.Errorf("o Telegram não confirmou %s", method)
	}
	return nil
}

func (m moderator) syncBans(ctx context.Context) {
	for ctx.Err() == nil {
		var groupID, userID int64
		query, cancel := context.WithTimeout(ctx, 5*time.Second)
		err := m.store.db.QueryRow(query, `
			SELECT group_id, user_id FROM macunaima_ban_pending
			WHERE eligible AND COALESCE(retry_at, '-infinity') <= now()
			ORDER BY retry_at NULLS FIRST, group_id, user_id
			LIMIT 1`).Scan(&groupID, &userID)
		cancel()
		if err != nil {
			if !errors.Is(err, pgx.ErrNoRows) && ctx.Err() == nil {
				log.Print("Falha ao consultar banimentos pendentes no PostgreSQL")
			}
			pause(ctx, 2*time.Second)
			continue
		}
		syncCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		err = m.withBanUser(syncCtx, userID, func(conn *pgxpool.Conn) error {
			return m.syncBan(syncCtx, conn, groupID, userID, nil)
		})
		cancel()
		if err != nil && ctx.Err() == nil {
			// Sem um nome salvo, o registro mostra apenas o ID.
			var name string
			lookup, cancel := context.WithTimeout(ctx, 5*time.Second)
			_ = m.store.db.QueryRow(lookup, `
				SELECT user_name FROM macunaima_bans
				WHERE user_id = $1 AND (group_id = $2 OR is_global) AND user_name <> ''
				ORDER BY group_id = $2 DESC LIMIT 1`, userID, groupID).Scan(&name)
			cancel()
			m.recordGroup(ctx, groupID, 0, "Falha ao sincronizar banimento", "Usuário "+auditMember(name, userID))
		}
		pause(ctx, time.Second)
	}
}
