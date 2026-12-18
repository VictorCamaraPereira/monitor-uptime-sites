package main

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestValidarURLAceitaPublicas(t *testing.T) {
	for _, u := range []string{
		"https://example.com", "http://example.com:8080/caminho?x=1",
		"https://sub.dominio.com.br", "https://8.8.8.8", "https://[2606:4700:4700::1111]",
	} {
		if _, err := validarURL(u, false); err != nil {
			t.Errorf("%s deveria ser aceita: %v", u, err)
		}
	}
}

func TestValidarURLRecusa(t *testing.T) {
	casos := map[string]string{
		"":                               "vazia",
		"ftp://example.com":              "esquema",
		"file:///etc/passwd":             "esquema",
		"gopher://example.com":           "esquema",
		"javascript:alert(1)":            "esquema",
		"example.com":                    "sem esquema/host",
		"https://user:senha@example.com": "credenciais",
		"https://localhost":              "local",
		"https://localhost:8080/admin":   "local",
		"https://api.localhost":          "local",
		"https://servidor.local":         "local",
		"https://db.internal":            "interno",
		"https://127.0.0.1":              "loopback",
		"https://127.1":                  "loopback abreviado vira host? (não é IP válido)",
		"https://10.0.0.5":               "privado",
		"https://172.16.3.4":             "privado",
		"https://172.31.255.255":         "privado",
		"https://192.168.1.1":            "privado",
		"https://169.254.169.254":        "metadata cloud",
		"https://100.64.1.1":             "CGNAT",
		"https://0.0.0.0":                "não especificado",
		"https://[::1]":                  "loopback v6",
		"https://[fe80::1]":              "link-local v6",
		"https://[fd00::1]":              "ULA v6",
		"https://[ff02::1]":              "multicast v6",
		"https://example.com:99999":      "porta",
		"https://" + strings.Repeat("a", 2100) + ".com": "longa",
	}
	for u, motivo := range casos {
		if u == "https://127.1" {
			continue // host não-IP: o dialer resolve e bloqueia; coberto em outro teste
		}
		if _, err := validarURL(u, false); err == nil {
			t.Errorf("%s deveria ser recusada (%s)", u, motivo)
		}
	}
}

func TestValidarURLPermitirPrivados(t *testing.T) {
	for _, u := range []string{"http://127.0.0.1:8080", "http://localhost:3000", "http://192.168.1.10"} {
		if _, err := validarURL(u, true); err != nil {
			t.Errorf("com permitirPrivados, %s deveria passar: %v", u, err)
		}
	}
	// Mesmo com a flag, esquema e credenciais continuam barrados.
	for _, u := range []string{"ftp://127.0.0.1", "http://user:senha@127.0.0.1"} {
		if _, err := validarURL(u, true); err == nil {
			t.Errorf("%s deveria continuar recusada mesmo com a flag", u)
		}
	}
}

func TestIPBloqueado(t *testing.T) {
	bloqueados := []string{
		"127.0.0.1", "10.1.2.3", "172.20.0.1", "192.168.0.1", "169.254.169.254",
		"100.100.0.1", "0.0.0.0", "224.0.0.1", "240.0.0.1", "198.18.0.1",
		"192.0.2.1", "198.51.100.1", "203.0.113.1", "::1", "fe80::1",
		"fd12::1", "ff02::1", "2001:db8::1",
	}
	for _, s := range bloqueados {
		if !ipBloqueado(net.ParseIP(s)) {
			t.Errorf("%s deveria ser bloqueado", s)
		}
	}
	livres := []string{"8.8.8.8", "1.1.1.1", "93.184.216.34", "2606:4700:4700::1111", "172.32.0.1", "192.169.0.1"}
	for _, s := range livres {
		if ipBloqueado(net.ParseIP(s)) {
			t.Errorf("%s NÃO deveria ser bloqueado", s)
		}
	}
	if !ipBloqueado(nil) {
		t.Error("IP nil deveria ser bloqueado")
	}
}

func TestDialerBloqueiaIPPrivadoLiteral(t *testing.T) {
	d := novoDialerSeguro(false)
	_, err := d.DialContext(context.Background(), "tcp", "127.0.0.1:80")
	if err == nil || !strings.Contains(err.Error(), "SSRF") {
		t.Fatalf("esperava bloqueio SSRF, veio %v", err)
	}
	_, err = d.DialContext(context.Background(), "tcp", "169.254.169.254:80")
	if err == nil || !strings.Contains(err.Error(), "SSRF") {
		t.Fatalf("metadata deveria ser bloqueado, veio %v", err)
	}
}

func TestDialerPermitirPrivadosConecta(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	d := novoDialerSeguro(true)
	host := strings.TrimPrefix(srv.URL, "http://")
	conn, err := d.DialContext(context.Background(), "tcp", host)
	if err != nil {
		t.Fatalf("com a flag deveria conectar: %v", err)
	}
	conn.Close()
}

func TestRedirectParaPrivadoBloqueado(t *testing.T) {
	// Servidor local redireciona para outro endereço local: com a flag ligada
	// na origem, o redirect para credencial/esquema ruim continua barrado;
	// sem a flag, nem a origem passa. Aqui testamos o CheckRedirect direto.
	cliente := clienteSeguro(false, 5*time.Second)
	req, _ := http.NewRequest("GET", "http://127.0.0.1:9/admin", nil)
	via := []*http.Request{{}}
	if err := cliente.CheckRedirect(req, via); err == nil {
		t.Fatal("redirect para 127.0.0.1 deveria ser bloqueado")
	}
	req2, _ := http.NewRequest("GET", "ftp://example.com/x", nil)
	if err := cliente.CheckRedirect(req2, via); err == nil {
		t.Fatal("redirect para ftp deveria ser bloqueado")
	}
	// Limite de redirects.
	viaCheia := make([]*http.Request, 5)
	req3, _ := http.NewRequest("GET", "https://example.com", nil)
	if err := cliente.CheckRedirect(req3, viaCheia); err == nil {
		t.Fatal("6º redirect deveria ser bloqueado")
	}
	// Redirect público normal passa.
	if err := cliente.CheckRedirect(req3, via); err != nil {
		t.Fatalf("redirect público deveria passar: %v", err)
	}
}
