package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func chamar(t *testing.T, metodo, caminho, corpo string, cookie *http.Cookie) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(metodo, caminho, strings.NewReader(corpo))
	req.Header.Set("Content-Type", "application/json")
	if cookie != nil {
		req.AddCookie(cookie)
	}
	rec := httptest.NewRecorder()
	Handler(rec, req)
	return rec
}

func TestDemoFluxoCompleto(t *testing.T) {
	os.Unsetenv("BLOB_READ_WRITE_TOKEN")
	os.Unsetenv("CRON_SECRET")
	t.Setenv("UPTIME_DADOS_FILE", filepath.Join(t.TempDir(), "dados.json"))

	rec := chamar(t, "POST", "/api/auth/registrar",
		`{"nome":"Teste","email":"teste@exemplo.com","senha":"senha-teste-123"}`, nil)
	if rec.Code != http.StatusCreated {
		t.Fatalf("registrar: HTTP %d %s", rec.Code, rec.Body)
	}
	var cookie *http.Cookie
	for _, c := range rec.Result().Cookies() {
		if c.Name == cookieSessao {
			cookie = c
		}
	}
	if cookie == nil {
		t.Fatal("sem cookie de sessão")
	}

	rec = chamar(t, "GET", "/api/sites", "", cookie)
	var lista struct {
		Sites []Resumo `json:"sites"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &lista); err != nil || len(lista.Sites) != 3 {
		t.Fatalf("sites de exemplo: %d err=%v corpo=%s", len(lista.Sites), err, rec.Body)
	}

	// Rodada do relógio externo: checa os vencidos (rede real).
	req := httptest.NewRequest("GET", "/api/cron/checar", nil)
	req.Header.Set("User-Agent", "cron-job.org")
	recCron := httptest.NewRecorder()
	Handler(recCron, req)
	var cron map[string]any
	if err := json.Unmarshal(recCron.Body.Bytes(), &cron); err != nil {
		t.Fatalf("cron JSON: %v %s", err, recCron.Body)
	}
	if cron["checados"] != float64(3) || cron["fonte"] != "cron-job.org" {
		t.Fatalf("cron inesperado: %v", cron)
	}
	t.Logf("cron: %v", cron)

	rec = chamar(t, "GET", "/api/status", "", nil)
	var status map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &status)
	if status["ultimaRodadaCron"] == nil || status["persistencia"] != "arquivo-local" {
		t.Fatalf("status inesperado: %v", status)
	}

	// Persistência: login de novo enxerga histórico das checagens.
	rec = chamar(t, "POST", "/api/auth/login",
		`{"email":"teste@exemplo.com","senha":"senha-teste-123"}`, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("login: HTTP %d %s", rec.Code, rec.Body)
	}
	for _, c := range rec.Result().Cookies() {
		if c.Name == cookieSessao {
			cookie = c
		}
	}
	rec = chamar(t, "GET", "/api/sites", "", cookie)
	_ = json.Unmarshal(rec.Body.Bytes(), &lista)
	comHistorico := 0
	for _, s := range lista.Sites {
		if len(s.Historico) > 0 {
			comHistorico++
		}
		t.Logf("%s estado=%s historico=%d", s.Nome, s.Estado, len(s.Historico))
	}
	if comHistorico != 3 {
		t.Fatalf("histórico não persistiu: %d/3", comHistorico)
	}

	// Rewrite ?__rota= também funciona.
	rec = chamar(t, "GET", "/api/index?__rota=status", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("__rota: HTTP %d", rec.Code)
	}
}
