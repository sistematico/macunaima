package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestDashboardHelp(t *testing.T) {
	panel := dashboard{basePath: "/painel", bot: telegramBot{Username: "macunaimabot"}}
	handler := panel.handler("admin", "senha-teste")
	req := httptest.NewRequest(http.MethodGet, "/painel/help", nil)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, req)
	if response.Code != http.StatusUnauthorized {
		t.Fatalf("ajuda sem autenticação: HTTP %d", response.Code)
	}
	req.SetBasicAuth("admin", "senha-teste")
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, req)
	if response.Code != http.StatusOK {
		t.Fatalf("ajuda: HTTP %d", response.Code)
	}
	body := response.Body.String()
	for _, want := range []string{`href="/painel/help" aria-current="page"`, `href="/painel/#grupos"`, "/role@macunaimabot", "/regras", "/config", "/ban", "/reportar", "/report<", "/del", "/apagar", "/captcha", "/ping", "/start cfg_", "/cancelar"} {
		if !strings.Contains(body, want) {
			t.Errorf("ajuda sem %q", want)
		}
	}
	if strings.Count(body, `aria-current="page"`) != 1 {
		t.Error("a ajuda deve ser a única página ativa")
	}
}
