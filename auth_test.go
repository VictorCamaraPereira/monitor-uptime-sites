package main

import (
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPBKDF2VetorConhecido(t *testing.T) {
	// Vetor clássico PBKDF2-HMAC-SHA256 ("password"/"salt", 1 iteração).
	dk := pbkdf2SHA256([]byte("password"), []byte("salt"), 1, 32)
	esperado := "120fb6cffcf8b32c43e7225256c4f837a86548c92ccc35480805987cb70be17b"
	if hex.EncodeToString(dk) != esperado {
		t.Fatalf("pbkdf2 fora do vetor: %x", dk)
	}
}

func TestHashSenhaComSaltENuncaTextoPuro(t *testing.T) {
	h1, err := hashSenha("minha-senha-secreta")
	if err != nil {
		t.Fatal(err)
	}
	h2, _ := hashSenha("minha-senha-secreta")
	if h1 == h2 {
		t.Error("salt deveria mudar o hash a cada vez")
	}
	if strings.Contains(h1, "minha-senha-secreta") || !strings.HasPrefix(h1, "pbkdf2-sha256$") {
		t.Errorf("hash suspeito: %s", h1)
	}
	if !verificarSenha("minha-senha-secreta", h1) || verificarSenha("errada", h1) {
		t.Error("verificação de senha falhou")
	}
	if verificarSenha("x", "lixo") {
		t.Error("hash inválido não pode verificar")
	}
}

func registrarViaAPI(t *testing.T, c *clienteTeste, nome, email, senha string) *clienteTeste {
	t.Helper()
	novo := &clienteTeste{handler: c.handler, loja: c.loja}
	rec := novo.requisitarSemAuth(t, "POST", "/api/auth/registrar",
		`{"nome":"`+nome+`","email":"`+email+`","senha":"`+senha+`"}`)
	if rec.Code != 201 {
		t.Fatalf("registrar %s: %d %s", email, rec.Code, rec.Body)
	}
	for _, cookie := range rec.Result().Cookies() {
		if cookie.Name == cookieSessao {
			novo.cookie = cookie
			if !cookie.HttpOnly {
				t.Error("cookie de sessão precisa ser HttpOnly")
			}
		}
	}
	if novo.cookie == nil {
		t.Fatal("sem cookie de sessão")
	}
	return novo
}

func TestAuthFluxoCompleto(t *testing.T) {
	cliente := servidorTeste(t) // conta teste@exemplo.com já logada

	// Sem login: API de sites fecha a porta.
	if rec := cliente.requisitarSemAuth(t, "GET", "/api/sites", ""); rec.Code != 401 {
		t.Errorf("sem auth deveria ser 401, veio %d", rec.Code)
	}
	if rec := cliente.requisitarSemAuth(t, "GET", "/api/auth/eu", ""); rec.Code != 401 {
		t.Errorf("/eu sem auth deveria ser 401, veio %d", rec.Code)
	}
	// E-mail duplicado (outra caixa) e senha curta.
	if rec := cliente.requisitarSemAuth(t, "POST", "/api/auth/registrar",
		`{"nome":"Outro","email":"TESTE@exemplo.com","senha":"senha-boa-123"}`); rec.Code != 409 {
		t.Errorf("e-mail duplicado deveria ser 409, veio %d", rec.Code)
	}
	if rec := cliente.requisitarSemAuth(t, "POST", "/api/auth/registrar",
		`{"nome":"Curto","email":"curto@exemplo.com","senha":"123"}`); rec.Code != 400 {
		t.Errorf("senha curta deveria ser 400, veio %d", rec.Code)
	}
	// Login errado não entrega se a conta existe.
	for _, corpo := range []string{
		`{"email":"teste@exemplo.com","senha":"senha-errada"}`,
		`{"email":"ninguem@exemplo.com","senha":"senha-errada"}`,
	} {
		if rec := cliente.requisitarSemAuth(t, "POST", "/api/auth/login", corpo); rec.Code != 401 {
			t.Errorf("login inválido deveria ser 401, veio %d", rec.Code)
		}
	}
	// Login certo + /eu.
	logado := &clienteTeste{handler: cliente.handler, loja: cliente.loja}
	rec := logado.requisitarSemAuth(t, "POST", "/api/auth/login",
		`{"email":"teste@exemplo.com","senha":"senha-de-teste"}`)
	if rec.Code != 200 {
		t.Fatalf("login: %d %s", rec.Code, rec.Body)
	}
	for _, cookie := range rec.Result().Cookies() {
		if cookie.Name == cookieSessao {
			logado.cookie = cookie
		}
	}
	rec = logado.requisitar(t, "GET", "/api/auth/eu", "")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "teste@exemplo.com") {
		t.Fatalf("/eu: %d %s", rec.Code, rec.Body)
	}
	if strings.Contains(rec.Body.String(), "senhaHash") || strings.Contains(rec.Body.String(), "pbkdf2") {
		t.Error("API vazou hash de senha")
	}
	// Logout mata a sessão no servidor (cookie velho não serve mais).
	if rec := logado.requisitar(t, "POST", "/api/auth/logout", ""); rec.Code != 204 {
		t.Fatalf("logout: %d", rec.Code)
	}
	if rec := logado.requisitar(t, "GET", "/api/auth/eu", ""); rec.Code != 401 {
		t.Errorf("sessão encerrada deveria dar 401, veio %d", rec.Code)
	}
}

func TestIsolamentoEntreContas(t *testing.T) {
	ana := servidorTeste(t)
	bia := registrarViaAPI(t, ana, "Bia", "bia@exemplo.com", "senha-da-bia")

	// Ana cadastra; Bia não vê, não edita, não exclui, não checa.
	rec := ana.requisitar(t, "POST", "/api/sites",
		`{"nome":"Site da Ana","url":"https://example.com","intervaloSeg":60,"timeoutSeg":5,"codigosAceitos":"200-399","ativo":true}`)
	if rec.Code != 201 {
		t.Fatalf("criar site da Ana: %d %s", rec.Code, rec.Body)
	}
	var criado Resumo
	if err := json.Unmarshal(rec.Body.Bytes(), &criado); err != nil {
		t.Fatal(err)
	}
	rec = bia.requisitar(t, "GET", "/api/sites", "")
	if strings.Contains(rec.Body.String(), "Site da Ana") || !strings.Contains(rec.Body.String(), `"sites":[]`) {
		t.Errorf("Bia viu site da Ana: %s", rec.Body)
	}
	if rec := bia.requisitar(t, "PUT", "/api/sites/"+criado.ID,
		`{"nome":"Invadido","url":"https://example.org","ativo":true}`); rec.Code != 404 {
		t.Errorf("editar site alheio deveria ser 404, veio %d", rec.Code)
	}
	if rec := bia.requisitar(t, "DELETE", "/api/sites/"+criado.ID, ""); rec.Code != 404 {
		t.Errorf("excluir site alheio deveria ser 404, veio %d", rec.Code)
	}
	if rec := bia.requisitar(t, "POST", "/api/sites/"+criado.ID+"/checar", ""); rec.Code != 404 {
		t.Errorf("checar site alheio deveria ser 404, veio %d", rec.Code)
	}
	// Mesma URL em outra conta: pode (duplicidade é por conta).
	if rec := bia.requisitar(t, "POST", "/api/sites",
		`{"nome":"Site da Bia","url":"https://example.com","ativo":true}`); rec.Code != 201 {
		t.Errorf("mesma URL em outra conta deveria poder: %d %s", rec.Code, rec.Body)
	}
	// Resumo também é só da conta.
	rec = ana.requisitar(t, "GET", "/api/resumo", "")
	if !strings.Contains(rec.Body.String(), `"total":1`) {
		t.Errorf("resumo da Ana: %s", rec.Body)
	}
	// Dono tentando forjar donoId no JSON: campo é descartado/recusado.
	rec = bia.requisitar(t, "POST", "/api/sites",
		`{"nome":"Forjado","url":"https://example.net","ativo":true,"donoId":"qualquer"}`)
	if rec.Code == 201 && strings.Contains(rec.Body.String(), `"donoId":"qualquer"`) {
		t.Error("cliente conseguiu forjar o dono do site")
	}
}

func TestAuthPersistenciaSemSenhaPura(t *testing.T) {
	caminho := filepath.Join(t.TempDir(), "dados.json")
	loja, err := abrirLoja(caminho, false)
	if err != nil {
		t.Fatal(err)
	}
	// Site antigo sem dono (dados.json de antes do auth).
	if _, err := loja.criar(Site{Nome: "Antigo", URL: "https://example.com", Ativo: true}); err != nil {
		t.Fatal(err)
	}
	usuario, token, err := loja.registrarUsuario("Victor", "victor@exemplo.com", "senha-super-secreta")
	if err != nil {
		t.Fatal(err)
	}
	// Primeira conta adota o site antigo.
	if sites := loja.listarDe(usuario.ID); len(sites) != 1 || sites[0].Nome != "Antigo" {
		t.Fatalf("adoção do site antigo falhou: %+v", sites)
	}
	bruto, err := os.ReadFile(caminho)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(bruto), "senha-super-secreta") {
		t.Error("senha em texto puro no dados.json!")
	}
	if strings.Contains(string(bruto), token) {
		t.Error("token de sessão cru no dados.json (só o hash pode ficar)")
	}
	if !strings.Contains(string(bruto), "pbkdf2-sha256$") {
		t.Error("hash PBKDF2 não persistiu")
	}
	// Reabrir: conta, sessão e site continuam lá.
	loja2, err := abrirLoja(caminho, false)
	if err != nil {
		t.Fatal(err)
	}
	if quem, ok := loja2.usuarioDaSessao(token); !ok || quem.Email != "victor@exemplo.com" {
		t.Errorf("sessão não sobreviveu ao restart: %+v %v", quem, ok)
	}
	if _, _, err := loja2.autenticar("victor@exemplo.com", "senha-super-secreta"); err != nil {
		t.Errorf("login após restart: %v", err)
	}
	// Sessão expirada não autentica.
	loja2.sessoes = append(loja2.sessoes, Sessao{
		TokenHash: hashToken("token-velho"), UsuarioID: usuario.ID,
		ExpiraEm: time.Now().Add(-time.Hour),
	})
	if _, ok := loja2.usuarioDaSessao("token-velho"); ok {
		t.Error("sessão expirada autenticou")
	}
}

func TestExemplosPorContaNova(t *testing.T) {
	loja, _ := abrirLoja("", false)
	loja.semearAoCriar = true
	ana, _, err := loja.registrarUsuario("Ana", "ana@exemplo.com", "senha-da-ana")
	if err != nil {
		t.Fatal(err)
	}
	bia, _, err := loja.registrarUsuario("Bia", "bia@exemplo.com", "senha-da-bia")
	if err != nil {
		t.Fatal(err)
	}
	if len(loja.listarDe(ana.ID)) != 3 || len(loja.listarDe(bia.ID)) != 3 {
		t.Errorf("cada conta deveria nascer com 3 exemplos: ana=%d bia=%d",
			len(loja.listarDe(ana.ID)), len(loja.listarDe(bia.ID)))
	}
	// Excluir exemplo de uma não mexe na outra.
	primeiro := loja.listarDe(ana.ID)[0]
	if err := loja.removerDe(ana.ID, primeiro.ID); err != nil {
		t.Fatal(err)
	}
	if len(loja.listarDe(bia.ID)) != 3 {
		t.Error("excluir da Ana mexeu nos sites da Bia")
	}
}

func TestCSRFOrigemEstranha(t *testing.T) {
	cliente := servidorTeste(t)
	req, _ := http.NewRequest("POST", "/api/sites", strings.NewReader(
		`{"nome":"X","url":"https://example.com","ativo":true}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "https://site-malvado.example")
	req.AddCookie(cliente.cookie)
	rec := httptest.NewRecorder()
	cliente.handler.ServeHTTP(rec, req)
	if rec.Code != 403 {
		t.Errorf("Origin estranha deveria dar 403, veio %d", rec.Code)
	}
}
