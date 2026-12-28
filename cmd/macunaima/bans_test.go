package main

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestPunishmentDurationUnits(t *testing.T) {
	previous := punishment{Action: banMember, Minutes: 90}
	for _, test := range []struct {
		unit, quantity string
		minutes        int
	}{
		{"minutes", "2", 2},
		{"hours", "2", 120},
		{"days", "2", 2880},
		{"months", "2", 86400},
		{"months", "13", 0},
		{"hours", "9223372036854775807", 0},
		{"invalid", "2", 0},
	} {
		t.Run(test.unit+"/"+test.quantity, func(t *testing.T) {
			form := url.Values{
				"spam_action": {"3"}, "spam_unit": {test.unit}, "spam_duration": {test.quantity},
			}
			if p := readPunishment(form, "spam", previous); p.Minutes != test.minutes || p.Action != banMember {
				t.Fatalf("punição inesperada: %+v", p)
			}
			form.Set("spam_permanent", "on")
			if p := readPunishment(form, "spam", previous); p.Minutes != previous.Minutes || p.Action != banMemberPermanently {
				t.Fatalf("banimento permanente inesperado: %+v", p)
			}
			form.Set("spam_action", "2")
			if p := readPunishment(form, "spam", previous); p.Minutes != test.minutes || p.Action != muteMember {
				t.Fatalf("silêncio inesperado: %+v", p)
			}
		})
	}
}

func TestDashboardBanScopeAndRevocation(t *testing.T) {
	store := dashboardStore{db: openDashboardTestDB(t)}
	ctx := t.Context()
	for _, group := range []dashboardGroup{{ID: -1, Title: "Origem"}, {ID: -2, Title: "Outro grupo"}} {
		if err := store.register(ctx, group); err != nil {
			t.Fatal(err)
		}
	}
	member := func(status string, until int64) telegramMember {
		return telegramMember{Status: status, UntilDate: until}
	}
	until := time.Now().Add(time.Hour).Unix()
	members := map[int64]telegramMember{
		-1: member("member", 0),
		-2: member("kicked", until),
		-3: member("administrator", 0),
		-4: member("left", 0),
	}
	lostResponse := true
	m := moderator{
		store: store, bot: telegramBot{ID: 123},
		client: &http.Client{Transport: telegramTransportFunc(func(r *http.Request) (*http.Response, error) {
			err := r.ParseForm()
			if err != nil {
				t.Fatal(err)
			}
			groupID, _ := strconv.ParseInt(r.Form.Get("chat_id"), 10, 64)
			if r.Form.Get("user_id") != "456" {
				t.Fatalf("usuário inesperado: %v", r.Form)
			}
			current := members[groupID]
			payload := "true"
			switch method := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]; method {
			case "getChatMember":
				payload = fmt.Sprintf(`{"status":%q,"until_date":%d}`, current.Status, current.UntilDate)
			case "banChatMember":
				if current.isAdmin() {
					t.Fatal("tentativa de banir administrador")
				}
				expiration, _ := strconv.ParseInt(r.Form.Get("until_date"), 10, 64)
				members[groupID] = member("kicked", expiration)
				if groupID == -4 && lostResponse {
					lostResponse = false
					return &http.Response{StatusCode: 502, Body: http.NoBody}, nil
				}
			case "unbanChatMember":
				if r.Form.Get("only_if_banned") != "true" || current.Status != "kicked" {
					t.Fatalf("revogação inesperada: %v", r.Form)
				}
				members[groupID] = member("left", 0)
			default:
				t.Fatalf("método inesperado: %s", method)
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"ok":true,"result":` + payload + `}`))}, nil
		})},
	}
	for _, id := range []int64{-1, -2, -3} {
		if !m.handleUpdate(ctx, telegramUpdate{MyChatMember: &telegramMemberUpdate{
			Chat: telegramChat{ID: id, Type: "supergroup"},
			New:  telegramMember{Status: "administrator", CanRestrictMembers: true},
		}}) {
			t.Fatalf("falha ao registrar supergrupo %d", id)
		}
	}
	localBan := func(groupID, until int64) {
		t.Helper()
		if err := m.withBanUser(ctx, 456, func(conn *pgxpool.Conn) error {
			return saveLocalBan(ctx, conn, groupID, 456, until, "spam", "Ana @ana")
		}); err != nil {
			t.Fatal(err)
		}
	}
	sync := func(groupID int64) error {
		t.Helper()
		return m.withBanUser(ctx, 456, func(conn *pgxpool.Conn) error {
			return m.syncBan(ctx, conn, groupID, 456, nil)
		})
	}
	mustSync := func(groupIDs ...int64) {
		t.Helper()
		for _, id := range groupIDs {
			if err := sync(id); err != nil {
				t.Fatalf("sincronizar %d: %v", id, err)
			}
		}
	}
	handler := (dashboard{store: store, basePath: "/painel", csrf: "csrf-teste"}).handler("admin", "senha")
	request := func(method, path string, form url.Values) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, "/painel"+path, strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.SetBasicAuth("admin", "senha")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}
	postChange := func(action, end string) *httptest.ResponseRecorder {
		t.Helper()
		return request("POST", "/bans/-1/456", url.Values{"action": {action}, "until": {end}, "csrf": {"csrf-teste"}})
	}
	change := func(action, end string) {
		t.Helper()
		w := postChange(action, end)
		if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/painel/bans?changed=1" {
			t.Fatalf("%s: HTTP %d: %s", action, w.Code, w.Body)
		}
	}
	settings := url.Values{
		"csrf": {"csrf-teste"}, "warning_limit": {"3"},
		"spam_action": {"3"}, "spam_duration": {"2"}, "spam_unit": {"hours"},
		"nudity_action": {"3"}, "nudity_duration": {""}, "nudity_unit": {"months"}, "nudity_permanent": {"on"},
	}
	if w := request("POST", "/groups/-1", settings); w.Code != http.StatusSeeOther {
		t.Fatalf("salvar preferências: HTTP %d: %s", w.Code, w.Body)
	}
	group, err := store.settings(ctx, -1)
	if err != nil || group.SpamPunishment != (punishment{Action: banMember, Minutes: 120, Unit: "hours"}) ||
		group.NudityPunishment.Action != banMemberPermanently {
		t.Fatalf("preferências persistidas: %+v, %v", group.groupSettings, err)
	}
	localBan(-1, 0)
	localBan(-2, until)
	mustSync(-1, -2)
	change("global", "")
	w := request("GET", "/bans", nil)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "Tornar local") || !strings.Contains(w.Body.String(), "Alteração pendente") {
		t.Fatalf("lista de banimentos: HTTP %d: %s", w.Code, w.Body)
	}
	mustSync(-1, -2, -3)
	if members[-2] != member("kicked", 0) || !members[-3].isAdmin() {
		t.Fatalf("alcance global inesperado: %+v", members)
	}
	if err := store.trackBanGroup(ctx, -4, true); err != nil {
		t.Fatal(err)
	}
	if err := sync(-4); err == nil || members[-4] != member("kicked", 0) {
		t.Fatalf("falha de resposta não simulada: %+v, %v", members[-4], err)
	}
	mustSync(-4)
	for _, end := range []string{"", "inválido", time.Now().UTC().Add(-time.Hour).Format(banEndLayout),
		time.Now().UTC().Add(367 * 24 * time.Hour).Format(banEndLayout)} {
		if w := postChange("end", end); w.Code != http.StatusBadRequest {
			t.Fatalf("término inválido %q: HTTP %d: %s", end, w.Code, w.Body)
		}
	}
	for _, duration := range []time.Duration{30 * time.Minute, 2 * time.Hour} {
		end := time.Now().UTC().Add(duration).Truncate(time.Minute)
		change("end", end.Format(banEndLayout))
		w := request("GET", "/bans", nil)
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Tornar permanente") ||
			!strings.Contains(w.Body.String(), `value="`+end.Format(banEndLayout)+`"`) {
			t.Fatalf("edição de término: HTTP %d: %s", w.Code, w.Body)
		}
		mustSync(-1, -2, -3, -4)
		if members[-1] != member("kicked", end.Unix()) || members[-2] != member("kicked", max(until, end.Unix())) ||
			!members[-3].isAdmin() || members[-4] != member("kicked", end.Unix()) {
			t.Fatalf("término inesperado: %+v", members)
		}
	}
	change("permanent", "")
	mustSync(-1, -2, -3, -4)
	if members[-1] != member("kicked", 0) || members[-2] != member("kicked", 0) ||
		!members[-3].isAdmin() || members[-4] != member("kicked", 0) {
		t.Fatalf("banimento permanente inesperado: %+v", members)
	}
	change("local", "")
	mustSync(-1, -2, -3, -4)
	if members[-1] != member("kicked", 0) || members[-2] != member("kicked", until) || members[-4].Status != "left" {
		t.Fatalf("alcance local inesperado: %+v", members)
	}
	change("revoke", "")
	mustSync(-1)
	if members[-1].Status != "left" || members[-2] != member("kicked", until) {
		t.Fatalf("revogação inesperada: %+v", members)
	}
}

func TestPunishmentDescription(t *testing.T) {
	for _, tc := range []struct {
		p    punishment
		want string
	}{
		{punishment{Action: muteMember, Minutes: 15}, "silêncio por 15 minutos"},
		{punishment{Action: banMember, Minutes: 60, Unit: "hours"}, "banimento por 1 hora"},
		{punishment{Action: banMember, Minutes: 3 * 24 * 60, Unit: "days"}, "banimento por 3 dias"},
		{punishment{Action: muteMember, Minutes: 60 * 24 * 60, Unit: "months"}, "silêncio por 2 meses"},
		{punishment{Action: muteMember, Minutes: 90, Unit: "hours"}, "silêncio por 90 minutos"},
		{punishment{Action: banMemberPermanently}, "banimento permanente"},
	} {
		if got := tc.p.describe(); got != tc.want {
			t.Errorf("%+v: %q, esperava %q", tc.p, got, tc.want)
		}
	}
}
