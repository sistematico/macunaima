package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

var errGeminiPaused = errors.New("a API Gemini retornou HTTP 429")
var errGeminiBudgetExhausted = errors.New("orçamento de requisições Gemini esgotado")

type geminiQuota struct {
	requestInterval time.Duration
	requestsPerDay  int
}

func readGeminiQuota() (geminiQuota, error) {
	rpm, err := geminiLimit("GEMINI_REQUESTS_PER_MINUTE", 5)
	if err != nil {
		return geminiQuota{}, err
	}
	rpd, err := geminiLimit("GEMINI_REQUESTS_PER_DAY", 100)
	if err != nil {
		return geminiQuota{}, err
	}
	return geminiQuota{requestInterval: time.Minute / time.Duration(rpm), requestsPerDay: rpd}, nil
}

func geminiLimit(name string, fallback int) (int, error) {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return fallback, nil
	}
	value, err := strconv.ParseInt(raw, 10, 32)
	if err != nil || value <= 0 {
		return 0, fmt.Errorf("defina %s como um número inteiro positivo", name)
	}
	return int(value), nil
}

// O /role usa no máximo um décimo do orçamento diário. O restante fica para a moderação.
func (q geminiQuota) rolesPerDay() int {
	return max(1, q.requestsPerDay/10)
}

var errGeminiDisabled = errors.New("Gemini desativado pelos filtros do grupo")

type geminiRequest struct {
	groupID  int64
	spamOnly bool
	agenda   bool
	photo    string
}

func (m moderator) reserveRequest(parent context.Context, request geminiRequest) error {
	ctx, cancel := context.WithTimeout(parent, 2*time.Second)
	defer cancel()
	var tx pgx.Tx
	var err error
	query := m.store.db.QueryRow
	if request.photo != "" {
		tx, err = m.store.db.Begin(ctx)
		if err != nil {
			return errors.New("falha ao iniciar reserva de avatar")
		}
		defer tx.Rollback(ctx)
		if err := request.reserveAvatar(ctx, tx); err != nil {
			return err
		}
		query = tx.QueryRow
	}
	// Releia os filtros na mesma instrução que consome a cota, inclusive nas retentativas.
	var enabled, reserved bool
	err = query(ctx, quotaSQL, m.geminiQuota.requestInterval.Seconds(), m.geminiQuota.requestsPerDay, request.groupID, request.spamOnly, request.agenda, m.geminiQuota.rolesPerDay()).Scan(&enabled, &reserved)
	if err != nil {
		return errors.New("falha ao reservar uma requisição Gemini no PostgreSQL")
	}
	if !enabled {
		return errGeminiDisabled
	}
	if !reserved {
		return errGeminiBudgetExhausted
	}
	if tx != nil && tx.Commit(ctx) != nil {
		return errors.New("falha ao confirmar reserva de avatar")
	}
	return nil
}

const quotaSQL = `
		WITH eligible AS (
			SELECT id FROM macunaima_groups
			WHERE id = $3 AND (spam_enabled OR (NOT $4::boolean AND nudity_enabled))
		), quota_day AS (
			SELECT (now() AT TIME ZONE 'America/Los_Angeles')::date AS today FROM eligible
		), reserved AS (
			UPDATE macunaima_gemini_quota AS q
			SET quota_day = today,
			    requests = CASE WHEN q.quota_day = today THEN q.requests + 1 ELSE 1 END,
			    role_requests = CASE WHEN q.quota_day = today THEN q.role_requests ELSE 0 END + $5::boolean::integer,
			    next_request_at = now() + make_interval(secs => $1)
			FROM quota_day
			WHERE q.singleton AND q.next_request_at <= now() AND (NOT $5::boolean OR q.role_after <= now())
            AND (q.quota_day <> today OR q.requests < $2)
			AND (NOT $5::boolean OR q.quota_day <> today OR q.role_requests < $6)
			RETURNING 1
		)
		SELECT EXISTS (SELECT FROM eligible), EXISTS (SELECT FROM reserved)`

func geminiRetryAfter(retryAfter string) time.Duration {
	if seconds, err := strconv.ParseInt(retryAfter, 10, 32); err == nil {
		return time.Duration(seconds) * time.Second
	}
	if retryAt, err := http.ParseTime(retryAfter); err == nil {
		return time.Until(retryAt)
	}
	return 0
}

// A cota do projeto é única. Um 429 pausa tudo, e a agenda espera mais para dar prioridade à moderação.
func (m moderator) pauseGeminiRequests(parent context.Context, delay time.Duration, agenda bool) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(parent), 2*time.Second)
	defer cancel()
	_, err := m.store.db.Exec(ctx, `
		UPDATE macunaima_gemini_quota
		SET next_request_at = GREATEST(next_request_at, now() + make_interval(secs => $1)),
		    role_after = CASE WHEN $2 THEN GREATEST(role_after, now() + GREATEST(make_interval(secs => $1), interval '1 hour')) ELSE role_after END
		WHERE singleton`, delay.Seconds(), agenda)
	if err != nil {
		return errors.New("a API Gemini retornou HTTP 429 e houve falha ao gravar a pausa no PostgreSQL")
	}
	return fmt.Errorf("%w. Chamadas pausadas por %s", errGeminiPaused, delay.Round(time.Second))
}

// O banco calcula a virada do dia no mesmo fuso usado pela reserva, inclusive no horário de verão.
func (m moderator) roleWait(ctx context.Context) (time.Duration, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	var seconds float64
	err := m.store.db.QueryRow(ctx, `
 WITH quota_day AS (SELECT (now() AT TIME ZONE 'America/Los_Angeles')::date AS today)
 SELECT extract(epoch FROM greatest(now(),next_request_at,role_after,
 CASE WHEN q.quota_day=today AND (requests >= $1 OR role_requests >= $2)
 THEN (today+1)::timestamp AT TIME ZONE 'America/Los_Angeles' END) - now())::float8
 FROM macunaima_gemini_quota q,quota_day WHERE singleton`, m.geminiQuota.requestsPerDay, m.geminiQuota.rolesPerDay()).Scan(&seconds)
	return time.Duration(seconds * float64(time.Second)), err
}
