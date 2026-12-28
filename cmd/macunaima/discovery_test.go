package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestRestrictedDiscoveryStatus(t *testing.T) {
	member := telegramMember{Status: "restricted"}
	if member.discoveryStatus() != "left" {
		t.Fatal("restricted non-member")
	}
	member.IsMember = true
	if member.discoveryStatus() != "restricted" {
		t.Fatal("restricted member")
	}
}

func TestDiscoveredGroups(t *testing.T) {
	ctx := t.Context()
	store := dashboardStore{db: openDashboardTestDB(t)}
	for _, id := range []int64{-41, -42} {
		if err := store.trackBanGroup(ctx, id, false); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.db.Exec(ctx, dashboardSchema); err != nil {
		t.Fatal(err)
	}
	leaves := 0
	client := &http.Client{Transport: telegramTransportFunc(func(r *http.Request) (*http.Response, error) {
		if err := r.ParseForm(); err != nil {
			t.Fatal(err)
		}
		id := r.Form.Get("chat_id")
		result := ""
		switch {
		case strings.HasSuffix(r.URL.Path, "/getChatMember"):
			if r.Form.Get("user_id") != "123" {
				t.Fatal("wrong user")
			}
			result = `{"status":"administrator"}`
			if id == "-42" {
				result = `{"status":"left"}`
			}
		case strings.HasSuffix(r.URL.Path, "/getChat") && id == "-41":
			result = `{"id":-41,"title":"Antigo","type":"supergroup"}`
		case strings.HasSuffix(r.URL.Path, "/leaveChat") && id == "-43" && r.Method == "POST":
			leaves++
			result = "true"
		default:
			t.Fatalf("unexpected request %s %s", r.URL.Path, id)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"ok":true,"result":` + result + `}`))}, nil
	})}
	m := moderator{store: store, client: client, bot: telegramBot{ID: 123}}
	if !m.refreshDiscovery(ctx) || !m.refreshDiscovery(ctx) || m.refreshDiscovery(ctx) {
		t.Fatal("historical checks")
	}
	chat := telegramChat{ID: -43, Type: "group", Title: "Novo & teste"}
	if !m.handleUpdate(ctx, telegramUpdate{Message: &telegramMessage{Chat: chat}}) {
		t.Fatal("message")
	}
	d := dashboard{store: store, client: client, bot: m.bot, basePath: "/bot", csrf: "csrf"}
	handler := d.handler("admin", "pass")
	request := func(path string, form url.Values, code int) string {
		t.Helper()
		method := "GET"
		if form != nil {
			method = "POST"
			form.Set("csrf", "csrf")
		}
		r := httptest.NewRequest(method, "/bot"+path, strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.SetBasicAuth("admin", "pass")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != code {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	page := request("/discovered", nil, 200)
	for _, want := range []string{"Antigo", "Sem registro", "Novo &amp; teste", "Em verificação", "/bot/groups"} {
		if !strings.Contains(page, want) {
			t.Fatal(want, page)
		}
	}
	request("/groups", url.Values{"chat_id": {"-41"}}, 303)
	request("/discovered/-41/leave", url.Values{"confirm": {"-41"}}, 409)
	change := func(status string) {
		if !m.handleUpdate(ctx, telegramUpdate{MyChatMember: &telegramMemberUpdate{Chat: chat, New: telegramMember{Status: status}}}) {
			t.Fatal(status)
		}
	}
	change("member")
	page = request("/discovered", nil, 200)
	if strings.Contains(page, "Antigo") || !strings.Contains(page, "Membro") {
		t.Fatal(page)
	}
	change("kicked")
	if strings.Contains(request("/discovered", nil, 200), "Novo") {
		t.Fatal("kicked group visible")
	}
	change("administrator")
	request("/discovered/-43/leave", url.Values{}, 400)
	request("/discovered/-43/leave", url.Values{"confirm": {"-43"}}, 303)
	if leaves != 1 || !strings.Contains(request("/discovered", nil, 200), "Nenhum grupo descoberto") {
		t.Fatal("leave")
	}
}
