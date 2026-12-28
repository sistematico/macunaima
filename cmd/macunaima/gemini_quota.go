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

func (m moderator) reserveGeminiRequest(parent context.Context) error {
	return m.reserveRequest(parent, nil)
}
func (m moderator) reserveRequest(parent context.Context, avatar *avatarReservation) error {
	ctx, cancel := context.WithTimeout(parent, 2*time.Second)
	defer cancel()
	var tx pgx.Tx
	var err error
	exec := m.store.db.Exec
	if avatar != nil {
		tx, err = m.store.db.Begin(ctx)
		if err != nil {
			return errors.New("falha ao iniciar reserva de avatar")
		}
		defer tx.Rollback(ctx)
		if err := avatar.reserve(ctx, tx); err != nil {
			return err
		}
		exec = tx.Exec
	}
	tag, err := exec(ctx, quotaSQL, m.geminiQuota.requestInterval.Seconds(), m.geminiQuota.requestsPerDay)
	if err != nil {
		return errors.New("falha ao reservar uma requisição Gemini no PostgreSQL")
	}
	if tag.RowsAffected() == 0 {
		return errGeminiBudgetExhausted
	}
	if tx != nil && tx.Commit(ctx) != nil {
		return errors.New("falha ao confirmar reserva de avatar")
	}
	return nil
}

const quotaSQL = `
		WITH quota_day AS (SELECT (now() AT TIME ZONE 'America/Los_Angeles')::date AS today)
		UPDATE macunaima_gemini_quota AS q
		SET quota_day = today,
		    requests = CASE WHEN q.quota_day = today THEN q.requests + 1 ELSE 1 END,
		    next_request_at = now() + make_interval(secs => $1)
		FROM quota_day
		WHERE q.singleton AND q.next_request_at <= now() AND (q.quota_day <> today OR q.requests < $2)`

func geminiRetryAfter(retryAfter string) time.Duration {
	if seconds, err := strconv.ParseInt(retryAfter, 10, 32); err == nil {
		return time.Duration(seconds) * time.Second
	}
	if retryAt, err := http.ParseTime(retryAfter); err == nil {
		return time.Until(retryAt)
	}
	return 0
}

func (m moderator) pauseGeminiRequests(parent context.Context, delay time.Duration) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(parent), 2*time.Second)
	defer cancel()
	_, err := m.store.db.Exec(ctx, `
		UPDATE macunaima_gemini_quota
		SET next_request_at = GREATEST(next_request_at, now() + make_interval(secs => $1))
		WHERE singleton`, delay.Seconds())
	if err != nil {
		return errors.New("a API Gemini retornou HTTP 429 e houve falha ao gravar a pausa no PostgreSQL")
	}
	return fmt.Errorf("%w. Chamadas pausadas por %s", errGeminiPaused, delay.Round(time.Second))
}

// O banco calcula a virada do dia no mesmo fuso usado pela reserva, inclusive no horário de verão.
func (m moderator) geminiWait(ctx context.Context) (time.Duration, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	var seconds float64
	err := m.store.db.QueryRow(ctx, `
 WITH quota_day AS (SELECT (now() AT TIME ZONE 'America/Los_Angeles')::date AS today)
 SELECT extract(epoch FROM greatest(now(),next_request_at,
 CASE WHEN q.quota_day=today AND requests >= $1
 THEN (today+1)::timestamp AT TIME ZONE 'America/Los_Angeles' END) - now())::float8
 FROM macunaima_gemini_quota q,quota_day WHERE singleton`, m.geminiQuota.requestsPerDay).Scan(&seconds)
	return time.Duration(seconds * float64(time.Second)), err
}
