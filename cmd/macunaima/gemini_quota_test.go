package main

import (
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"
)

func testGeminiQuota(t *testing.T, m moderator) {
	ctx := t.Context()
	calls := 0
	m.client = &http.Client{Transport: telegramTransportFunc(func(r *http.Request) (*http.Response, error) {
		calls++
		return &http.Response{
			StatusCode: http.StatusTooManyRequests,
			Header:     http.Header{"Retry-After": {"600"}},
			Body:       http.NoBody,
		}, nil
	})}

	// Simula a virada do dia sem depender da data ou do fuso da máquina.
	if _, err := m.store.db.Exec(ctx, `
		UPDATE macunaima_gemini_quota SET quota_day = quota_day - 1, requests = 100, next_request_at = '-infinity'`); err != nil {
		t.Fatal(err)
	}
	m.geminiQuota = geminiQuota{requestInterval: 12 * time.Second, requestsPerDay: 1}
	if _, err := m.detectSpam(ctx, "mensagem de teste", false, false); err == nil || !strings.Contains(err.Error(), "429") {
		t.Fatalf("esperava registrar a resposta 429: %v", err)
	}
	var requests int
	var paused bool
	err := m.store.db.QueryRow(ctx, `
		SELECT requests, next_request_at > now() + interval '9 minutes'
		FROM macunaima_gemini_quota WHERE singleton`).Scan(&requests, &paused)
	if err != nil || requests != 1 || !paused {
		t.Fatalf("contagem depois da virada=%d, Retry-After respeitado=%v, erro=%v", requests, paused, err)
	}

	m.geminiQuota.requestsPerDay = 2
	if _, err := m.detectSpam(ctx, "pausa ativa", false, false); !errors.Is(err, errGeminiBudgetExhausted) {
		t.Fatalf("esperava preservar a pausa: %v", err)
	}

	if _, err := m.store.db.Exec(ctx, `UPDATE macunaima_gemini_quota SET next_request_at = '-infinity'`); err != nil {
		t.Fatal(err)
	}
	m.geminiQuota.requestsPerDay = 1
	if _, err := m.detectSpam(ctx, "orçamento diário esgotado", false, false); !errors.Is(err, errGeminiBudgetExhausted) {
		t.Fatalf("esperava respeitar o orçamento diário: %v", err)
	}
	m.geminiQuota.requestsPerDay = 3
	if err := m.reserveGeminiRequest(ctx); err != nil {
		t.Fatalf("esperava reservar depois da pausa: %v", err)
	}
	if _, err := m.detectSpam(ctx, "intervalo mínimo ativo", false, false); !errors.Is(err, errGeminiBudgetExhausted) {
		t.Fatalf("esperava respeitar o intervalo entre chamadas: %v", err)
	}
	if calls != 1 {
		t.Fatalf("esperava uma única chamada HTTP ao Gemini, houve %d", calls)
	}
}
