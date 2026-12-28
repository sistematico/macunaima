package main

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestAvatarJoin(t *testing.T) {
	ctx := t.Context()
	db := openDashboardTestDB(t)
	if _, err := db.Exec(ctx, `INSERT INTO macunaima_groups(id,title) VALUES (-1,'A'),(-2,'B')`); err != nil {
		t.Fatal(err)
	}
	m := moderator{store: dashboardStore{db: db}, geminiKey: "test", avatars: make(chan avatarJob, 1), geminiQuota: geminiQuota{requestsPerDay: 1}}
	change := telegramMemberUpdate{Chat: telegramChat{ID: -1, Type: "group"}, Date: time.Now().Unix(), Old: telegramMember{Status: "left"}, New: telegramMember{Status: "member", User: telegramUser{ID: 42}}}
	update := telegramUpdate{ChatMember: &change}
	if !m.handleUpdate(ctx, update) || len(m.avatars) != 0 {
		t.Fatal("filtro deve iniciar desligado")
	}
	group, err := m.store.settings(ctx, -1)
	if err != nil {
		t.Fatal(err)
	}
	group.AvatarLimit = 2
	if err := m.store.save(ctx, -1, group.groupSettings); err != nil {
		t.Fatal(err)
	}
	if !m.handleUpdate(ctx, update) || len(m.avatars) != 0 {
		t.Fatal("avatar enfileirado com os dois filtros desligados")
	}
	group.NudityEnabled = true
	if err := m.store.save(ctx, -1, group.groupSettings); err != nil {
		t.Fatal(err)
	}
	if !m.handleUpdate(ctx, update) || len(m.avatars) != 1 {
		t.Fatal("entrada sem captcha não enfileirada")
	}
	job := <-m.avatars
	admin := true
	calls := 0
	m.client = &http.Client{Transport: telegramTransportFunc(func(r *http.Request) (*http.Response, error) {
		var body string
		switch {
		case strings.HasSuffix(r.URL.Path, "/getChatMember"):
			body = `{"ok":true,"result":{"status":"member"}}`
			if admin {
				body = `{"ok":true,"result":{"status":"administrator"}}`
			}
		case strings.HasSuffix(r.URL.Path, "/getUserProfilePhotos"):
			if admin || r.URL.Query().Get("limit") != "1" {
				t.Fatal("consulta indevida")
			}
			body = `{"ok":true,"result":{"photos":[[{"file_id":"photo","file_unique_id":"unique"}]]}}`
		case strings.HasSuffix(r.URL.Path, "/getFile"):
			body = `{"ok":true,"result":{"file_path":"photo.jpg"}}`
		case strings.HasSuffix(r.URL.Path, "/photo.jpg"):
			body = "\xff\xd8\xff"
		case r.URL.Host == "generativelanguage.googleapis.com":
			calls++
			payload, _ := io.ReadAll(r.Body)
			if !strings.Contains(string(payload), `"data":"/9j/"`) {
				t.Fatal("imagem ausente")
			}
			body = `{"candidates":[{"finishReason":"STOP","content":{"parts":[{"text":"{\"explicit\":true}"}]}}]}`
		default:
			t.Fatal("requisição inesperada")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}
	m.checkAvatar(ctx, job)
	admin = false
	m.checkAvatar(ctx, job)
	if calls != 1 {
		t.Fatalf("chamadas: %d", calls)
	}
	var count int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM macunaima_group_events WHERE group_id=-1 AND kind='Avatar suspeito'`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("alertas: %d, %v", count, err)
	}
	reserve := func(id int64, key string) error { return m.reserveRequest(ctx, geminiRequest{groupID: id, photo: key}) }
	if !errors.Is(reserve(-1, "second"), errGeminiBudgetExhausted) {
		t.Fatal("cota global ignorada")
	}
	m.geminiQuota.requestsPerDay = 10
	for _, a := range []geminiRequest{{groupID: -1, photo: "unique"}, {groupID: -2, photo: "second"}} {
		if !errors.Is(reserve(a.groupID, a.photo), errGeminiBudgetExhausted) {
			t.Fatal("repetição ou grupo desativado")
		}
	}
	if err := reserve(-1, "second"); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(reserve(-1, "third"), errGeminiBudgetExhausted) {
		t.Fatal("limite do grupo ignorado")
	}
}
