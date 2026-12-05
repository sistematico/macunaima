package main

import (
	"crypto/rand"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestDashboardGroupIsolation(t *testing.T) {
	dsn := os.Getenv("MACUNAIMA_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("defina MACUNAIMA_TEST_DATABASE_URL para testar com PostgreSQL")
	}

	ctx := t.Context()
	schema := pgx.Identifier{"panel_test_" + strings.ToLower(rand.Text())}.Sanitize()
	db, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal("configuração inválida do banco de teste")
	}
	defer db.Close()
	if _, err := db.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatalf("criar esquema de teste: %v", err)
	}
	defer db.Exec(ctx, "DROP SCHEMA "+schema+" CASCADE")

	config, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal("configuração inválida do banco de teste")
	}
	config.ConnConfig.RuntimeParams["search_path"] = schema
	testDB, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		t.Fatal("falha ao abrir o banco de teste")
	}
	defer testDB.Close()
	if _, err := testDB.Exec(ctx, dashboardSchema); err != nil {
		t.Fatalf("preparar tabelas: %v", err)
	}

	const basePath = "/macunaima"
	panel := dashboard{
		store: dashboardStore{db: testDB}, bot: telegramBot{ID: 123, Username: "MacunaimaBot"},
		csrf: "teste-csrf", basePath: basePath,
		client: &http.Client{Transport: telegramTransportFunc(func(r *http.Request) (*http.Response, error) {
			result := `{"status":"administrator"}`
			id := r.URL.Query().Get("chat_id")
			if strings.HasSuffix(r.URL.Path, "/getChat") {
				title := "Grupo Rio"
				if id == "-202" {
					title = "Grupo Serra"
				}
				result = `{"id":` + id + `,"title":"` + title + `","type":"supergroup"}`
			} else if r.URL.Query().Get("user_id") != "123" {
				t.Error("getChatMember deve consultar o próprio bot")
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(`{"ok":true,"result":` + result + `}`)),
			}, nil
		})},
	}
	handler := panel.handler("admin", "senha-teste")
	do := func(method, path string, form url.Values, htmx bool) *httptest.ResponseRecorder {
		t.Helper()
		request := httptest.NewRequest(method, basePath+path, strings.NewReader(form.Encode()))
		request.SetBasicAuth("admin", "senha-teste")
		if form != nil {
			request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
		if htmx {
			request.Header.Set("HX-Request", "true")
		}
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		return response
	}

	for _, id := range []string{"-101", "-202", "-101"} {
		response := do("POST", "/groups", url.Values{"chat_id": {id}, "csrf": {panel.csrf}}, true)
		if response.Code != 200 || response.Header().Get("HX-Redirect") != basePath+"/groups/"+id {
			t.Fatalf("cadastro de %s: %d %s", id, response.Code, response.Body)
		}
	}
	update := url.Values{"spam": {"on"}, "warning_limit": {"5"}}
	if response := do("POST", "/groups/-101", update, true); response.Code != 403 {
		t.Fatalf("gravação sem CSRF: HTTP %d", response.Code)
	}
	update.Set("csrf", panel.csrf)
	for range 2 {
		response := do("POST", "/groups/-101", update, true)
		if body := response.Body.String(); response.Code != 200 ||
			!strings.Contains(body, "Preferências salvas.") ||
			strings.Count(body, "Preferências atualizadas") != 1 ||
			strings.Count(body, "Grupo cadastrado") != 1 {
			t.Fatalf("salvar preferências: %d %s", response.Code, body)
		}
	}

	other := do("GET", "/groups/-202", nil, false)
	if body := other.Body.String(); other.Code != 200 ||
		!strings.Contains(body, `value="3"`) ||
		strings.Contains(body, "Preferências atualizadas") {
		t.Fatalf("preferências ou histórico vazaram entre grupos: %d %s", other.Code, body)
	}
	for _, query := range []string{"rIo", "-101"} {
		response := do("GET", "/?q="+query, nil, true)
		if body := response.Body.String(); response.Code != 200 ||
			!strings.Contains(body, "Grupo Rio") ||
			!strings.Contains(body, `href="/macunaima/groups/-101"`) ||
			strings.Contains(body, "Grupo Serra") ||
			strings.Contains(body, "<html") {
			t.Fatalf("busca parcial %q: %d %s", query, response.Code, body)
		}
	}
	full := do("GET", "/", nil, false)
	if !strings.Contains(full.Body.String(), `src="/macunaima/static/htmx-4.0.2.min.js"`) {
		t.Fatalf("caminho do HTMX sem prefixo: %s", full.Body)
	}
	if asset := do("GET", "/static/panel.css", nil, false); asset.Code != http.StatusOK {
		t.Fatalf("CSS sob o prefixo: HTTP %d", asset.Code)
	}
	native := do("POST", "/groups/-101", update, false)
	if native.Code != http.StatusSeeOther || native.Header().Get("Location") != basePath+"/groups/-101?saved=1" {
		t.Fatalf("redirecionamento sem HTMX: HTTP %d, %q", native.Code, native.Header().Get("Location"))
	}
}

func TestDashboardPublicRoute(t *testing.T) {
	handler := (dashboard{basePath: "/macunaima"}).handler("admin", "senha-teste")
	for path, expected := range map[string]int{
		"/": http.StatusNotFound, "/macunaima": http.StatusPermanentRedirect, "/macunaima/": http.StatusUnauthorized,
	} {
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, path, nil))
		if response.Code != expected {
			t.Errorf("%s: HTTP %d, esperado %d", path, response.Code, expected)
		}
		if expected == http.StatusUnauthorized && !strings.HasPrefix(response.Header().Get("WWW-Authenticate"), `Basic realm="Macunaima"`) {
			t.Error("a rota pública deve identificar a autenticação do painel")
		}
	}
}
