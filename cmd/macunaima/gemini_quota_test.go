package main

import (
	"errors"
	"io"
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
	if _, err := m.detectSpam(ctx, -101, "mensagem de teste", false, false); err == nil || !strings.Contains(err.Error(), "429") {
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
	if _, err := m.detectSpam(ctx, -101, "pausa ativa", false, false); !errors.Is(err, errGeminiBudgetExhausted) {
		t.Fatalf("esperava preservar a pausa: %v", err)
	}

	if _, err := m.store.db.Exec(ctx, `UPDATE macunaima_gemini_quota SET next_request_at = '-infinity'`); err != nil {
		t.Fatal(err)
	}
	m.geminiQuota.requestsPerDay = 1
	if _, err := m.detectSpam(ctx, -101, "orçamento diário esgotado", false, false); !errors.Is(err, errGeminiBudgetExhausted) {
		t.Fatalf("esperava respeitar o orçamento diário: %v", err)
	}
	m.geminiQuota.requestsPerDay = 3
	if err := m.reserveRequest(ctx, geminiRequest{groupID: -101, spamOnly: true}); err != nil {
		t.Fatalf("esperava reservar depois da pausa: %v", err)
	}
	if _, err := m.detectSpam(ctx, -101, "intervalo mínimo ativo", false, false); !errors.Is(err, errGeminiBudgetExhausted) {
		t.Fatalf("esperava respeitar o intervalo entre chamadas: %v", err)
	}
	if calls != 1 {
		t.Fatalf("esperava uma única chamada HTTP ao Gemini, houve %d", calls)
	}
}

func TestGeminiUnavailable(t *testing.T) {
	db := openDashboardTestDB(t)
	if _, err := db.Exec(t.Context(), `INSERT INTO macunaima_groups(id,title,spam_enabled) VALUES(-101,'Grupo',true)`); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name       string
		disconnect bool
		retryAfter string
		budget     int
		recover    bool
		wantCalls  int
	}{
		{name: "recuperação", budget: 2, recover: true, wantCalls: 2},
		{name: "conexão interrompida", disconnect: true, budget: 2, recover: true, wantCalls: 2},
		{name: "503 persistente", budget: 3, wantCalls: 2},
		{name: "orçamento esgotado", budget: 1, wantCalls: 1},
		{name: "espera longa", retryAfter: "60", budget: 2, wantCalls: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			if _, err := db.Exec(ctx, `
				UPDATE macunaima_gemini_quota SET requests = 0, next_request_at = '-infinity'`); err != nil {
				t.Fatal(err)
			}
			calls := 0
			m := moderator{
				store:       dashboardStore{db: db},
				geminiKey:   "test-key",
				geminiQuota: geminiQuota{requestsPerDay: tc.budget},
				client: &http.Client{Transport: telegramTransportFunc(func(r *http.Request) (*http.Response, error) {
					calls++
					if tc.disconnect && calls == 1 {
						return nil, io.EOF
					}
					if tc.recover && calls == 2 {
						return &http.Response{
							StatusCode: http.StatusOK,
							Body:       io.NopCloser(strings.NewReader(`{"candidates":[{"finishReason":"STOP","content":{"parts":[{"text":"{\"spam\":true}"}]}}]}`)),
						}, nil
					}
					return &http.Response{
						StatusCode: http.StatusServiceUnavailable,
						Header:     http.Header{"Retry-After": {tc.retryAfter}},
						Body:       http.NoBody,
					}, nil
				})},
			}
			spam, err := m.detectSpam(ctx, -101, "mensagem de teste", false, false)
			if tc.recover {
				if err != nil || !spam {
					t.Fatalf("esperava veredito após a nova tentativa, spam=%v, erro=%v", spam, err)
				}
			} else if spam || err == nil || !strings.Contains(err.Error(), "503") {
				t.Fatalf("esperava falha de análise HTTP 503, spam=%v, erro=%v", spam, err)
			}
			var requests int
			err = db.QueryRow(ctx, `SELECT requests FROM macunaima_gemini_quota WHERE singleton`).Scan(&requests)
			if err != nil || calls != tc.wantCalls || requests != tc.wantCalls {
				t.Fatalf("esperava %d chamadas reservadas, chamadas=%d, reservas=%d, erro=%v", tc.wantCalls, calls, requests, err)
			}
		})
	}
}

func TestGeminiGroupFilters(t *testing.T) {
	ctx := t.Context()
	db := openDashboardTestDB(t)
	if _, err := db.Exec(ctx, `INSERT INTO macunaima_groups(id,title,spam_enabled,nudity_enabled,avatar_limit)
 VALUES(-1,'Desligado',false,false,5),(-2,'Spam',true,false,0),(-3,'Nudez',false,true,0)`); err != nil {
		t.Fatal(err)
	}
	calls := 0
	m := moderator{store: dashboardStore{db: db}, geminiKey: "test", geminiQuota: geminiQuota{requestsPerDay: 10},
		roleSources: map[string][]string{"Campo Grande/MS": {"https://example.org/lazer"}}}
	m.client = &http.Client{Transport: telegramTransportFunc(func(r *http.Request) (*http.Response, error) {
		if strings.HasSuffix(r.URL.Path, "/getChat") {
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"ok":true,"result":{"username":"campo_grande_ms"}}`))}, nil
		}
		if r.URL.Host == "www.sympla.com.br" {
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`<html></html>`))}, nil
		}
		if r.URL.Host != "generativelanguage.googleapis.com" {
			t.Fatal("requisição inesperada")
		}
		calls++
		return &http.Response{StatusCode: 503, Body: http.NoBody}, nil
	})}
	m.checkAvatar(ctx, avatarJob{groupID: -1, userID: 42})
	result := m.todayRole(ctx, telegramMessage{Chat: telegramChat{ID: -1}}, nil, time.Now(), false)
	if !result.retryAt.IsZero() || !strings.Contains(result.text, noRole) {
		t.Fatal(result)
	}
	for _, request := range []geminiRequest{{groupID: -1, photo: "foto"}, {groupID: -1, spamOnly: true}, {groupID: -3, spamOnly: true}, {groupID: -4}} {
		if _, err := m.requestGemini(ctx, nil, request); !errors.Is(err, errGeminiDisabled) {
			t.Fatalf("%+v: %v", request, err)
		}
	}
	if calls != 0 {
		t.Fatalf("chamadas indevidas: %d", calls)
	}
	m.auditGeminiRetry = func(error, time.Duration) {
		if _, err := db.Exec(ctx, "UPDATE macunaima_groups SET spam_enabled=false WHERE id=-2"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := m.detectSpam(ctx, -2, "teste", false, false); !errors.Is(err, errGeminiDisabled) {
		t.Fatal(err)
	}
	var requests, photos int
	if err := db.QueryRow(ctx, `SELECT requests,cardinality(avatar_photos) FROM macunaima_gemini_quota, macunaima_groups WHERE id=-1`).Scan(&requests, &photos); err != nil {
		t.Fatal(err)
	}
	if requests != 1 || calls != 1 || photos != 0 {
		t.Fatalf("reservas=%d chamadas=%d fotos=%d", requests, calls, photos)
	}
}
