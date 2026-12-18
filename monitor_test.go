package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCodigoAceito(t *testing.T) {
	casos := []struct {
		spec   string
		codigo int
		quer   bool
	}{
		{"200-399", 200, true}, {"200-399", 301, true}, {"200-399", 404, false},
		{"200-399", 500, false}, {"200", 200, true}, {"200", 201, false},
		{"200,301,404", 404, true}, {"200,301", 302, false},
		{"200-204,301", 203, true}, {"200-204,301", 301, true}, {"200-204,301", 302, false},
		{"", 200, true}, {"", 500, false}, {" 200 - 399 ", 200, true},
		{"lixo", 200, false},
	}
	for _, c := range casos {
		if got := codigoAceito(c.spec, c.codigo); got != c.quer {
			t.Errorf("codigoAceito(%q,%d)=%v, queria %v", c.spec, c.codigo, got, c.quer)
		}
	}
}

func TestValidarSpecCodigos(t *testing.T) {
	for _, ok := range []string{"", "200", "200-399", "200,301", "200-204, 301"} {
		if err := validarSpecCodigos(ok); err != nil {
			t.Errorf("%q deveria ser válida: %v", ok, err)
		}
	}
	for _, ruim := range []string{"99", "600", "399-200", "abc", "200,,301", "200-abc", "-200"} {
		if err := validarSpecCodigos(ruim); err == nil {
			t.Errorf("%q deveria ser inválida", ruim)
		}
	}
}

func TestNormalizarPadroesEValidacoes(t *testing.T) {
	s := Site{Nome: "  Exemplo ", URL: "https://example.com"}
	if err := s.normalizar(false); err != nil {
		t.Fatal(err)
	}
	if s.IntervaloSeg != 60 || s.TimeoutSeg != 10 || s.CodigosAceitos != "200-399" || s.Nome != "Exemplo" {
		t.Errorf("padrões errados: %+v", s)
	}
	invalidos := []Site{
		{Nome: "", URL: "https://example.com"},
		{Nome: strings.Repeat("a", 81), URL: "https://example.com"},
		{Nome: "x", URL: "https://example.com", IntervaloSeg: 5},
		{Nome: "x", URL: "https://example.com", IntervaloSeg: 999999},
		{Nome: "x", URL: "https://example.com", TimeoutSeg: 61},
		{Nome: "x", URL: "https://example.com", CodigosAceitos: "999"},
		{Nome: "x", URL: "https://127.0.0.1"},
		{Nome: "x", URL: "https://example.com", PalavraChave: strings.Repeat("a", 121)},
	}
	for i, inv := range invalidos {
		if err := inv.normalizar(false); err == nil {
			t.Errorf("caso %d deveria falhar: %+v", i, inv)
		}
	}
}

func historicoDe(padrao string, latencia int64) []Checagem {
	base := time.Now().Add(-time.Hour)
	var h []Checagem
	for i, c := range padrao {
		h = append(h, Checagem{
			Em:   base.Add(time.Duration(i) * time.Minute),
			NoAr: c == '1', LatenciaMs: latencia, StatusHTTP: 200,
		})
	}
	return h
}

func TestResumirEstadosEStats(t *testing.T) {
	agora := time.Now()
	base := Site{Nome: "x", URL: "https://example.com", IntervaloSeg: 60, Ativo: true}

	s := base
	if r := resumir(s, agora); r.Estado != "aguardando" || r.UptimePct != nil {
		t.Errorf("sem histórico: %+v", r)
	}
	s = base
	s.Ativo = false
	if r := resumir(s, agora); r.Estado != "pausado" {
		t.Errorf("pausado sem histórico: %s", r.Estado)
	}
	s = base
	s.Historico = historicoDe("1111", 100)
	r := resumir(s, agora)
	if r.Estado != "no-ar" || *r.UptimePct != 100 || *r.LatenciaMediaMs != 100 || r.FalhasSeguidas != 0 {
		t.Errorf("tudo no ar: %+v uptime=%v", r, r.UptimePct)
	}
	s.Historico = historicoDe("110", 100)
	r = resumir(s, agora)
	if r.Estado != "fora" || r.FalhasSeguidas != 1 || r.ForaDesde == nil {
		t.Errorf("caiu agora: %+v", r)
	}
	if *r.UptimePct < 66 || *r.UptimePct > 67 {
		t.Errorf("uptime 2/3 errado: %v", *r.UptimePct)
	}
	s.Historico = historicoDe("100", 100)
	r = resumir(s, agora)
	if r.FalhasSeguidas != 2 || !r.ForaDesde.Equal(s.Historico[1].Em) {
		t.Errorf("fora desde deveria ser a 1ª falha seguida: %+v", r)
	}
	s.Historico = historicoDe("1", 2500)
	if r := resumir(s, agora); r.Estado != "lento" {
		t.Errorf("latência alta deveria ser lento: %s", r.Estado)
	}
	s.Historico = historicoDe("1", 1999)
	if r := resumir(s, agora); r.Estado != "no-ar" {
		t.Errorf("1999ms ainda é no-ar: %s", r.Estado)
	}
	// Latência média ignora falhas.
	s.Historico = []Checagem{
		{Em: agora, NoAr: true, LatenciaMs: 100},
		{Em: agora, NoAr: false, LatenciaMs: 9000},
		{Em: agora, NoAr: true, LatenciaMs: 300},
	}
	if r := resumir(s, agora); *r.LatenciaMediaMs != 200 {
		t.Errorf("média deveria ignorar falha: %v", *r.LatenciaMediaMs)
	}
}

func TestDevidoParaChecagem(t *testing.T) {
	agora := time.Now()
	s := Site{Ativo: true, IntervaloSeg: 60}
	if !devidoParaChecagem(s, agora) {
		t.Error("nunca checou = devido")
	}
	s.Historico = []Checagem{{Em: agora.Add(-30 * time.Second)}}
	if devidoParaChecagem(s, agora) {
		t.Error("30s de 60s não é devido")
	}
	s.Historico = []Checagem{{Em: agora.Add(-61 * time.Second)}}
	if !devidoParaChecagem(s, agora) {
		t.Error("61s de 60s é devido")
	}
	s.Ativo = false
	if devidoParaChecagem(s, agora) {
		t.Error("pausado nunca é devido")
	}
}

// --- Checagem HTTP contra servidor local (flag de privados ligada) ---

func siteLocal(url string) Site {
	return Site{Nome: "local", URL: url, IntervaloSeg: 60, TimeoutSeg: 5, CodigosAceitos: "200-399", Ativo: true}
}

func TestChecarSucesso(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "<h1>Example Domain</h1>")
	}))
	defer srv.Close()
	v := novoVerificador(true)
	c := v.checar(context.Background(), siteLocal(srv.URL))
	if !c.NoAr || c.StatusHTTP != 200 || c.Erro != "" {
		t.Fatalf("checagem deveria passar: %+v", c)
	}
}

func TestChecarPalavraChave(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "página de manutenção")
	}))
	defer srv.Close()
	v := novoVerificador(true)
	s := siteLocal(srv.URL)
	s.PalavraChave = "MANUTENÇÃO" // caixa não importa
	if c := v.checar(context.Background(), s); !c.NoAr {
		t.Fatalf("palavra-chave presente (outra caixa): %+v", c)
	}
	s.PalavraChave = "bem-vindo"
	c := v.checar(context.Background(), s)
	if c.NoAr || !strings.Contains(c.Erro, "palavra-chave") {
		t.Fatalf("palavra-chave ausente deveria derrubar: %+v", c)
	}
}

func TestChecarStatusForaDoAceito(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()
	v := novoVerificador(true)
	c := v.checar(context.Background(), siteLocal(srv.URL))
	if c.NoAr || c.StatusHTTP != 500 {
		t.Fatalf("500 deveria ser fora: %+v", c)
	}
	s := siteLocal(srv.URL)
	s.CodigosAceitos = "200,500"
	if c := v.checar(context.Background(), s); !c.NoAr {
		t.Fatalf("500 aceito explicitamente deveria passar: %+v", c)
	}
}

func TestChecarRedirect(t *testing.T) {
	destino := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "chegou")
	}))
	defer destino.Close()
	origem := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, destino.URL, http.StatusFound)
	}))
	defer origem.Close()
	v := novoVerificador(true)
	if c := v.checar(context.Background(), siteLocal(origem.URL)); !c.NoAr {
		t.Fatalf("redirect normal deveria passar: %+v", c)
	}
	// Loop de redirect estoura o limite.
	loop := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, r.URL.String(), http.StatusFound)
	}))
	defer loop.Close()
	if c := v.checar(context.Background(), siteLocal(loop.URL)); c.NoAr {
		t.Fatalf("loop de redirect deveria falhar: %+v", c)
	}
}

func TestChecarTimeout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(2 * time.Second)
		fmt.Fprint(w, "tarde demais")
	}))
	defer srv.Close()
	v := novoVerificador(true)
	s := siteLocal(srv.URL)
	s.TimeoutSeg = 1
	inicio := time.Now()
	c := v.checar(context.Background(), s)
	if c.NoAr {
		t.Fatalf("timeout deveria derrubar: %+v", c)
	}
	if time.Since(inicio) > 1800*time.Millisecond {
		t.Fatal("checagem demorou além do timeout")
	}
}

func TestChecarServidorFora(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	url := srv.URL
	srv.Close() // porta fechada
	v := novoVerificador(true)
	c := v.checar(context.Background(), siteLocal(url))
	if c.NoAr || c.Erro == "" {
		t.Fatalf("porta fechada deveria ser fora com erro: %+v", c)
	}
}

func TestChecarBloqueiaPrivadoSemFlag(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "segredo interno")
	}))
	defer srv.Close()
	v := novoVerificador(false) // padrão seguro
	c := v.checar(context.Background(), siteLocal(srv.URL))
	if c.NoAr {
		t.Fatal("sem a flag, 127.0.0.1 nunca pode ser checado")
	}
}

// --- Loja ---

func TestLojaCRUD(t *testing.T) {
	l, err := abrirLoja("", false)
	if err != nil {
		t.Fatal(err)
	}
	criado, err := l.criar(Site{Nome: "A", URL: "https://example.com", Ativo: true})
	if err != nil {
		t.Fatal(err)
	}
	if criado.ID == "" || criado.CriadoEm.IsZero() {
		t.Errorf("criado sem id/data: %+v", criado)
	}
	if _, err := l.criar(Site{Nome: "dup", URL: "https://EXAMPLE.com", Ativo: true}); err == nil {
		t.Error("URL duplicada (outra caixa) deveria falhar")
	}
	atualizado, err := l.atualizar(criado.ID, Site{Nome: "A2", URL: "https://example.org", Ativo: false})
	if err != nil || atualizado.Nome != "A2" || !atualizado.CriadoEm.Equal(criado.CriadoEm) {
		t.Errorf("atualizar: %+v %v", atualizado, err)
	}
	if _, err := l.atualizar("inexistente", Site{Nome: "x", URL: "https://example.net"}); err != errNaoEncontrado {
		t.Errorf("atualizar inexistente: %v", err)
	}
	if err := l.remover(criado.ID); err != nil {
		t.Fatal(err)
	}
	if err := l.remover(criado.ID); err != errNaoEncontrado {
		t.Errorf("remover de novo: %v", err)
	}
	if !l.vazio() {
		t.Error("loja deveria estar vazia")
	}
}

func TestLojaHistoricoLimitado(t *testing.T) {
	l, _ := abrirLoja("", false)
	criado, _ := l.criar(Site{Nome: "A", URL: "https://example.com", Ativo: true})
	for i := 0; i < maxHistorico+25; i++ {
		_, err := l.registrarChecagem(criado.ID, Checagem{Em: time.Now(), NoAr: true, LatenciaMs: int64(i)})
		if err != nil {
			t.Fatal(err)
		}
	}
	site, _ := l.buscar(criado.ID)
	if len(site.Historico) != maxHistorico {
		t.Fatalf("histórico deveria travar em %d, tem %d", maxHistorico, len(site.Historico))
	}
	if site.Historico[len(site.Historico)-1].LatenciaMs != int64(maxHistorico+24) {
		t.Error("a última checagem deveria ser a mais recente")
	}
}

func TestLojaPersistencia(t *testing.T) {
	caminho := filepath.Join(t.TempDir(), "sub", "dados.json")
	l, err := abrirLoja(caminho, false)
	if err != nil {
		t.Fatal(err)
	}
	criado, err := l.criar(Site{Nome: "Persistido", URL: "https://example.com", Ativo: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := l.registrarChecagem(criado.ID, Checagem{Em: time.Now(), NoAr: true, StatusHTTP: 200, LatenciaMs: 42}); err != nil {
		t.Fatal(err)
	}
	l2, err := abrirLoja(caminho, false)
	if err != nil {
		t.Fatal(err)
	}
	site, existe := l2.buscar(criado.ID)
	if !existe || site.Nome != "Persistido" || len(site.Historico) != 1 || site.Historico[0].LatenciaMs != 42 {
		t.Fatalf("reabertura perdeu dados: %+v", site)
	}
	// Arquivo corrompido = erro claro, não silêncio.
	if err := os.WriteFile(caminho, []byte("{quebrado"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := abrirLoja(caminho, false); err == nil {
		t.Error("arquivo corrompido deveria dar erro")
	}
}

func TestLojaListarOrdenaForaPrimeiro(t *testing.T) {
	l, _ := abrirLoja("", false)
	ok, _ := l.criar(Site{Nome: "Bom", URL: "https://example.com", Ativo: true})
	ruim, _ := l.criar(Site{Nome: "Ruim", URL: "https://example.org", Ativo: true})
	_, _ = l.registrarChecagem(ok.ID, Checagem{Em: time.Now(), NoAr: true, LatenciaMs: 50})
	_, _ = l.registrarChecagem(ruim.ID, Checagem{Em: time.Now(), NoAr: false, Erro: "caiu"})
	lista := l.listar()
	if len(lista) != 2 || lista[0].Nome != "Ruim" {
		t.Fatalf("fora do ar deveria vir primeiro: %+v", lista)
	}
}

func TestSemearExemplos(t *testing.T) {
	l, _ := abrirLoja("", false)
	l.semearExemplos()
	if len(l.listar()) != 3 {
		t.Fatalf("esperava 3 exemplos, veio %d", len(l.listar()))
	}
}
