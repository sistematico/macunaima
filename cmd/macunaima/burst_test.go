package main

import (
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestSpamInputUndoesDisguises(t *testing.T) {
	var message telegramMessage
	if err := json.Unmarshal([]byte(`{"text":"𝓝𝓸𝓿\u200b𝓲𝓷𝓱𝓸 exam\u200bple.org",
		"external_reply":{},"quote":{"text":"citação externa"},
		"poll":{"question":"Quem curte?","options":[{"text":"Chama"}]},
		"reply_markup":{"inline_keyboard":[[{"text":"Entrar","url":"https://hidden.example"}]]}}`), &message); err != nil {
		t.Fatal(err)
	}
	input, hasLink := message.spamInput(true)
	for _, want := range []string{"Novinho example.org", "citação externa", "Quem curte?", "Chama", "Entrar", "https://hidden.example"} {
		if !hasLink || !strings.Contains(input, want) {
			t.Errorf("%q ausente de %q", want, input)
		}
	}
	if input, _ := message.spamInput(false); strings.Contains(input, "example") {
		t.Errorf("link disfarçado mantido com a análise desligada: %q", input)
	}
	message.ExternalReply = nil
	if input, _ := message.spamInput(true); strings.Contains(input, "citação externa") {
		t.Error("a citação de outro membro do grupo foi atribuída ao autor")
	}
}

func TestBurstWindowAndEdits(t *testing.T) {
	m := moderator{bursts: make(map[burstKey]*spamBurst)}
	now := time.Now()
	add := func(group, user, id int64, text string, at time.Time) string {
		message := telegramMessage{ID: id, From: &telegramUser{ID: user}, Chat: telegramChat{ID: group}}
		input, _ := m.addToBurst(&message, text, false, at).input()
		return input
	}
	add(-1, 1, 1, "Alguém", now)
	add(-1, 1, 2, "curte", now.Add(time.Second))
	if got := add(-1, 1, 1, "Quem", now.Add(2*time.Second)); got != "Quem\ncurte" {
		t.Errorf("edição: %q", got)
	}
	if got := add(-1, 2, 3, "outro autor", now); got != "outro autor" {
		t.Errorf("autores misturados: %q", got)
	}
	if got := add(-2, 1, 4, "outro grupo", now); got != "outro grupo" {
		t.Errorf("grupos misturados: %q", got)
	}
	if got := add(-1, 1, 5, "depois", now.Add(burstWindow+3*time.Second)); got != "depois" {
		t.Errorf("mensagens antigas mantidas: %q", got)
	}
}

func TestFragmentedSpam(t *testing.T) {
	db := openDashboardTestDB(t)
	ctx := t.Context()
	store := dashboardStore{db: db}
	if err := store.register(ctx, dashboardGroup{ID: -1, Title: "Grupo"}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `UPDATE macunaima_groups SET spam_enabled = true, spam_action = 3, spam_minutes = 60`); err != nil {
		t.Fatal(err)
	}
	status := "member"
	var deleted []string
	warnings, analyses := 0, 0
	m := moderator{
		store: store, geminiKey: "teste", geminiQuota: geminiQuota{requestsPerDay: 100},
		bursts: make(map[burstKey]*spamBurst),
		client: &http.Client{Transport: telegramTransportFunc(func(r *http.Request) (*http.Response, error) {
			body := ""
			if r.URL.Host == "generativelanguage.googleapis.com" {
				analyses++
				payload, _ := io.ReadAll(r.Body)
				verdict := "false"
				if strings.Contains(string(payload), `Alguém\nCurte um\nNovinho\nDotado`) {
					verdict = "true"
				}
				body = `{"candidates":[{"finishReason":"STOP","content":{"parts":[{"text":"{\"spam\":` + verdict + `}"}]}}]}`
			} else {
				if err := r.ParseForm(); err != nil {
					t.Fatal(err)
				}
				result := "true"
				switch r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:] {
				case "getChatMember":
					result = `{"status":"` + status + `"}`
				case "deleteMessage":
					deleted = append(deleted, r.Form.Get("message_id"))
				case "sendMessage":
					warnings++
					result = `{"message_id":99}`
				default:
					t.Fatalf("método inesperado: %s", r.URL.Path)
				}
				body = `{"ok":true,"result":` + result + `}`
			}
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
		})},
	}
	send := func() {
		t.Helper()
		for i, text := range []string{"Alguém", "Curte um", "Novinho", "Dotado"} {
			m.moderate(ctx, &telegramMessage{ID: int64(10 + i), Text: text, From: &telegramUser{ID: 456},
				Chat: telegramChat{ID: -1, Type: "supergroup"}})
		}
	}

	send()
	if !m.flushBursts(ctx, time.Now()) || analyses != 0 {
		t.Fatalf("os fragmentos deviam esperar a continuação: análises=%d", analyses)
	}
	// Sem orçamento, a sequência continua pendente.
	if _, err := db.Exec(ctx, `UPDATE macunaima_gemini_quota SET next_request_at = now() + interval '1 hour'`); err != nil {
		t.Fatal(err)
	}
	if !m.flushBursts(ctx, time.Now().Add(burstDelay)) || analyses != 0 || len(deleted) != 0 {
		t.Fatalf("a falta de orçamento descartou a sequência: análises=%d, remoções=%v", analyses, deleted)
	}
	if _, err := db.Exec(ctx, `UPDATE macunaima_gemini_quota SET next_request_at = '-infinity'`); err != nil {
		t.Fatal(err)
	}
	if m.flushBursts(ctx, time.Now().Add(burstDelay)) || analyses != 1 || warnings != 1 ||
		!slices.Equal(deleted, []string{"10", "11", "12", "13"}) {
		t.Fatalf("análises=%d, avisos=%d, remoções=%v", analyses, warnings, deleted)
	}

	// Quem vira administrador durante a espera continua isento.
	deleted = nil
	send()
	status = "administrator"
	if m.flushBursts(ctx, time.Now().Add(burstDelay)) || len(deleted) != 0 || warnings != 1 {
		t.Fatalf("administrador punido: avisos=%d, remoções=%v", warnings, deleted)
	}
	send()
	if len(m.bursts) != 0 {
		t.Fatal("mensagens de administrador entraram na análise")
	}
}
