package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// clienteTeste: handler + cookie de uma conta de teste já logada.
type clienteTeste struct {
	handler http.Handler
	cookie  *http.Cookie
	loja    *loja
}

func novoClienteTeste(t *testing.T, loja *loja, verificador *verificador) *clienteTeste {
	t.Helper()
	srv := &servidor{loja: loja, verificador: verificador}
	cliente := &clienteTeste{handler: srv.rotas(), loja: loja}
	rec := cliente.requisitarSemAuth(t, "POST", "/api/auth/registrar",
		`{"nome":"Teste","email":"teste@exemplo.com","senha":"senha-de-teste"}`)
	if rec.Code != 201 {
		t.Fatalf("registrar conta de teste: %d %s", rec.Code, rec.Body)
	}
	for _, c := range rec.Result().Cookies() {
		if c.Name == cookieSessao {
			cliente.cookie = c
		}
	}
	if cliente.cookie == nil {
		t.Fatal("cadastro não devolveu cookie de sessão")
	}
	return cliente
}

func servidorTeste(t *testing.T) *clienteTeste {
	t.Helper()
	loja, err := abrirLoja("", true) // privados liberados só no teste
	if err != nil {
		t.Fatal(err)
	}
	return novoClienteTeste(t, loja, novoVerificador(true))
}

func (c *clienteTeste) requisitarSemAuth(t *testing.T, metodo, caminho, corpo string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(metodo, caminho, strings.NewReader(corpo))
	if corpo != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	c.handler.ServeHTTP(rec, req)
	return rec
}

func (c *clienteTeste) requisitar(t *testing.T, metodo, caminho, corpo string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(metodo, caminho, strings.NewReader(corpo))
	if corpo != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.cookie != nil {
		req.AddCookie(c.cookie)
	}
	rec := httptest.NewRecorder()
	c.handler.ServeHTTP(rec, req)
	return rec
}

func TestAPIFluxoCompleto(t *testing.T) {
	handler := servidorTeste(t)

	rec := handler.requisitar(t, "GET", "/api/sites", "")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"sites":[]`) {
		t.Fatalf("lista vazia: %d %s", rec.Code, rec.Body)
	}

	rec = handler.requisitar(t, "POST", "/api/sites",
		`{"nome":"Exemplo","url":"https://example.com","intervaloSeg":60,"timeoutSeg":5,"codigosAceitos":"200-399","ativo":true}`)
	if rec.Code != 201 {
		t.Fatalf("criar: %d %s", rec.Code, rec.Body)
	}
	var criado Resumo
	if err := json.Unmarshal(rec.Body.Bytes(), &criado); err != nil || criado.ID == "" {
		t.Fatalf("resposta de criação: %v %+v", err, criado)
	}

	rec = handler.requisitar(t, "PUT", "/api/sites/"+criado.ID,
		`{"nome":"Exemplo 2","url":"https://example.com","intervaloSeg":30,"timeoutSeg":5,"codigosAceitos":"200","ativo":false}`)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "Exemplo 2") {
		t.Fatalf("atualizar: %d %s", rec.Code, rec.Body)
	}

	rec = handler.requisitar(t, "GET", "/api/resumo", "")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"total":1`) {
		t.Fatalf("resumo: %d %s", rec.Code, rec.Body)
	}

	rec = handler.requisitar(t, "DELETE", "/api/sites/"+criado.ID, "")
	if rec.Code != 204 {
		t.Fatalf("excluir: %d", rec.Code)
	}
	rec = handler.requisitar(t, "DELETE", "/api/sites/"+criado.ID, "")
	if rec.Code != 404 {
		t.Fatalf("excluir de novo deveria ser 404: %d", rec.Code)
	}
}

func TestAPIErros(t *testing.T) {
	handler := servidorTeste(t)
	casos := []struct {
		metodo, caminho, corpo string
		esperado               int
	}{
		{"POST", "/api/sites", `{quebrado`, 400},
		{"POST", "/api/sites", `{"nome":"x","url":"ftp://example.com"}`, 400},
		{"POST", "/api/sites", `{"nome":"","url":"https://example.com"}`, 400},
		{"POST", "/api/sites", `{"nome":"x","url":"https://example.com","campoInventado":1}`, 400},
		{"PUT", "/api/sites/naoexiste", `{"nome":"x","url":"https://example.com"}`, 404},
		{"POST", "/api/sites/naoexiste/checar", "", 404},
		{"GET", "/api/inexistente", "", 404},
	}
	for _, c := range casos {
		rec := handler.requisitar(t, c.metodo, c.caminho, c.corpo)
		if rec.Code != c.esperado {
			t.Errorf("%s %s: veio %d, queria %d (%s)", c.metodo, c.caminho, rec.Code, c.esperado, rec.Body)
		}
	}
}

func TestAPIBloqueiaSSRFPorPadrao(t *testing.T) {
	loja, _ := abrirLoja("", false) // padrão seguro
	handler := novoClienteTeste(t, loja, novoVerificador(false))
	for _, url := range []string{
		"http://127.0.0.1:8080/admin", "http://169.254.169.254/latest/meta-data/",
		"http://192.168.1.1", "http://localhost:3000",
	} {
		corpo := `{"nome":"ataque","url":"` + url + `","ativo":true}`
		rec := handler.requisitar(t, "POST", "/api/sites", corpo)
		if rec.Code != 400 {
			t.Errorf("%s deveria ser recusada com 400, veio %d", url, rec.Code)
		}
	}
}

func TestAPIChecarAgora(t *testing.T) {
	alvo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(200)
		_, _ = w.Write([]byte("tudo certo"))
	}))
	defer alvo.Close()
	handler := servidorTeste(t)
	rec := handler.requisitar(t, "POST", "/api/sites",
		`{"nome":"Alvo","url":"`+alvo.URL+`","intervaloSeg":60,"timeoutSeg":5,"codigosAceitos":"200-399","palavraChave":"tudo certo","ativo":true}`)
	if rec.Code != 201 {
		t.Fatalf("criar alvo: %d %s", rec.Code, rec.Body)
	}
	var criado Resumo
	_ = json.Unmarshal(rec.Body.Bytes(), &criado)
	rec = handler.requisitar(t, "POST", "/api/sites/"+criado.ID+"/checar", "")
	if rec.Code != 200 {
		t.Fatalf("checar: %d %s", rec.Code, rec.Body)
	}
	var resumo Resumo
	if err := json.Unmarshal(rec.Body.Bytes(), &resumo); err != nil {
		t.Fatal(err)
	}
	if resumo.Estado != "no-ar" || resumo.UltimaChecagem == nil || !resumo.UltimaChecagem.NoAr {
		t.Fatalf("deveria estar no ar: %+v", resumo)
	}
}

func TestPaginaInicialECabecalhos(t *testing.T) {
	handler := servidorTeste(t)
	rec := handler.requisitar(t, "GET", "/", "")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "Painel da Estação") {
		t.Fatalf("página inicial: %d", rec.Code)
	}
	if rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Error("faltou X-Content-Type-Options")
	}
	if rec.Header().Get("Content-Security-Policy") == "" {
		t.Error("faltou CSP")
	}
	rec = handler.requisitar(t, "GET", "/app.js", "")
	if rec.Code != 200 {
		t.Fatalf("app.js: %d", rec.Code)
	}
}
