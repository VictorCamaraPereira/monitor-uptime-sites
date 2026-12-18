package main

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
)

//go:embed web
var arquivosWeb embed.FS

type servidor struct {
	loja        *loja
	verificador *verificador
}

func escreverJSON(w http.ResponseWriter, status int, valor any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(valor)
}

func escreverErro(w http.ResponseWriter, status int, err error) {
	escreverJSON(w, status, map[string]string{"erro": err.Error()})
}

func decodificarSite(w http.ResponseWriter, r *http.Request) (Site, bool) {
	var s Site
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64*1024))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&s); err != nil {
		escreverErro(w, http.StatusBadRequest, fmt.Errorf("JSON inválido: %v", err))
		return Site{}, false
	}
	// Campos gerenciados pelo servidor não vêm do cliente.
	s.ID, s.CriadoEm, s.Historico, s.DonoID = "", time.Time{}, nil, ""
	return s, true
}

type credenciais struct {
	Nome  string `json:"nome"`
	Email string `json:"email"`
	Senha string `json:"senha"`
}

func decodificarCredenciais(w http.ResponseWriter, r *http.Request) (credenciais, bool) {
	var c credenciais
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16*1024))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c); err != nil {
		escreverErro(w, http.StatusBadRequest, fmt.Errorf("JSON inválido: %v", err))
		return credenciais{}, false
	}
	return c, true
}

// usuarioAutenticado lê o cookie de sessão; sem sessão válida, 401.
func (srv *servidor) usuarioAutenticado(w http.ResponseWriter, r *http.Request) (Usuario, bool) {
	cookie, err := r.Cookie(cookieSessao)
	if err == nil {
		if usuario, ok := srv.loja.usuarioDaSessao(cookie.Value); ok {
			return usuario, true
		}
	}
	escreverErro(w, http.StatusUnauthorized, errNaoAutenticado)
	return Usuario{}, false
}

func (srv *servidor) rotas() http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("POST /api/auth/registrar", func(w http.ResponseWriter, r *http.Request) {
		c, ok := decodificarCredenciais(w, r)
		if !ok {
			return
		}
		usuario, token, err := srv.loja.registrarUsuario(c.Nome, c.Email, c.Senha)
		if errors.Is(err, errEmailEmUso) {
			escreverErro(w, http.StatusConflict, err)
			return
		}
		if errors.Is(err, errDadosInvalidos) {
			escreverErro(w, http.StatusBadRequest, err)
			return
		}
		if err != nil {
			escreverErro(w, http.StatusInternalServerError, err)
			return
		}
		gravarCookieSessao(w, r, token)
		escreverJSON(w, http.StatusCreated, map[string]any{"usuario": usuario.publico()})
	})

	mux.HandleFunc("POST /api/auth/login", func(w http.ResponseWriter, r *http.Request) {
		c, ok := decodificarCredenciais(w, r)
		if !ok {
			return
		}
		usuario, token, err := srv.loja.autenticar(c.Email, c.Senha)
		if errors.Is(err, errCredenciais) {
			escreverErro(w, http.StatusUnauthorized, err)
			return
		}
		if err != nil {
			escreverErro(w, http.StatusInternalServerError, err)
			return
		}
		gravarCookieSessao(w, r, token)
		escreverJSON(w, http.StatusOK, map[string]any{"usuario": usuario.publico()})
	})

	mux.HandleFunc("POST /api/auth/logout", func(w http.ResponseWriter, r *http.Request) {
		if cookie, err := r.Cookie(cookieSessao); err == nil {
			srv.loja.encerrarSessao(cookie.Value)
		}
		apagarCookieSessao(w, r)
		w.WriteHeader(http.StatusNoContent)
	})

	mux.HandleFunc("GET /api/auth/eu", func(w http.ResponseWriter, r *http.Request) {
		usuario, ok := srv.usuarioAutenticado(w, r)
		if !ok {
			return
		}
		escreverJSON(w, http.StatusOK, map[string]any{"usuario": usuario.publico()})
	})

	mux.HandleFunc("GET /api/sites", func(w http.ResponseWriter, r *http.Request) {
		usuario, ok := srv.usuarioAutenticado(w, r)
		if !ok {
			return
		}
		escreverJSON(w, http.StatusOK, map[string]any{"sites": srv.loja.listarDe(usuario.ID)})
	})

	mux.HandleFunc("POST /api/sites", func(w http.ResponseWriter, r *http.Request) {
		usuario, ok := srv.usuarioAutenticado(w, r)
		if !ok {
			return
		}
		s, ok := decodificarSite(w, r)
		if !ok {
			return
		}
		criado, err := srv.loja.criarDe(usuario.ID, s)
		if err != nil {
			escreverErro(w, http.StatusBadRequest, err)
			return
		}
		// Primeira checagem já, sem travar a resposta.
		go func() {
			c := srv.verificador.checar(context.Background(), criado)
			_, _ = srv.loja.registrarChecagem(criado.ID, c)
		}()
		escreverJSON(w, http.StatusCreated, resumir(criado, time.Now()))
	})

	mux.HandleFunc("PUT /api/sites/{id}", func(w http.ResponseWriter, r *http.Request) {
		usuario, ok := srv.usuarioAutenticado(w, r)
		if !ok {
			return
		}
		s, ok := decodificarSite(w, r)
		if !ok {
			return
		}
		atualizado, err := srv.loja.atualizarDe(usuario.ID, r.PathValue("id"), s)
		if errors.Is(err, errNaoEncontrado) {
			escreverErro(w, http.StatusNotFound, err)
			return
		}
		if err != nil {
			escreverErro(w, http.StatusBadRequest, err)
			return
		}
		escreverJSON(w, http.StatusOK, resumir(atualizado, time.Now()))
	})

	mux.HandleFunc("DELETE /api/sites/{id}", func(w http.ResponseWriter, r *http.Request) {
		usuario, ok := srv.usuarioAutenticado(w, r)
		if !ok {
			return
		}
		if err := srv.loja.removerDe(usuario.ID, r.PathValue("id")); err != nil {
			escreverErro(w, http.StatusNotFound, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})

	mux.HandleFunc("POST /api/sites/{id}/checar", func(w http.ResponseWriter, r *http.Request) {
		usuario, ok := srv.usuarioAutenticado(w, r)
		if !ok {
			return
		}
		site, existe := srv.loja.buscarDe(usuario.ID, r.PathValue("id"))
		if !existe {
			escreverErro(w, http.StatusNotFound, errNaoEncontrado)
			return
		}
		c := srv.verificador.checar(r.Context(), site)
		resumo, err := srv.loja.registrarChecagem(site.ID, c)
		if err != nil {
			escreverErro(w, http.StatusInternalServerError, err)
			return
		}
		escreverJSON(w, http.StatusOK, resumo)
	})

	mux.HandleFunc("GET /api/resumo", func(w http.ResponseWriter, r *http.Request) {
		usuario, ok := srv.usuarioAutenticado(w, r)
		if !ok {
			return
		}
		sites := srv.loja.listarDe(usuario.ID)
		contagem := map[string]int{"total": len(sites), "no-ar": 0, "lento": 0, "fora": 0, "aguardando": 0, "pausado": 0}
		for _, s := range sites {
			contagem[s.Estado]++
		}
		escreverJSON(w, http.StatusOK, contagem)
	})

	web, err := fs.Sub(arquivosWeb, "web")
	if err != nil {
		panic(err)
	}
	mux.Handle("GET /", http.FileServerFS(web))

	return cabecalhosSeguranca(mux)
}

func cabecalhosSeguranca(proximo http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy",
			"default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; connect-src 'self'")
		if strings.HasPrefix(r.URL.Path, "/api/") {
			w.Header().Set("Cache-Control", "no-store")
			// CSRF: mutação com Origin de outro site não passa (cookie é
			// SameSite=Lax; isso aqui é o cinto junto do suspensório).
			if r.Method != http.MethodGet && r.Method != http.MethodHead {
				if origem := r.Header.Get("Origin"); origem != "" &&
					origem != "http://"+r.Host && origem != "https://"+r.Host {
					escreverErro(w, http.StatusForbidden, errors.New("origem não permitida"))
					return
				}
			}
		}
		proximo.ServeHTTP(w, r)
	})
}

func main() {
	porta := flag.Int("porta", 8080, "porta local do painel")
	caminhoDados := flag.String("dados", "dados.json", "arquivo JSON de persistência")
	permitirPrivados := flag.Bool("permitir-privados", false,
		"PERIGO: permite checar IPs privados/loopback (só desenvolvimento local; abre brecha de SSRF)")
	semExemplos := flag.Bool("sem-exemplos", false, "não cadastra sites de exemplo na primeira execução")
	flag.Parse()

	if *porta < 1 || *porta > 65535 {
		log.Fatalf("porta inválida: %d", *porta)
	}
	loja, err := abrirLoja(*caminhoDados, *permitirPrivados)
	if err != nil {
		log.Fatal(err)
	}
	// Exemplos agora nascem na conta nova (cada usuário com os seus);
	// sites antigos sem dono são adotados pela primeira conta criada.
	loja.semearAoCriar = !*semExemplos
	if *permitirPrivados {
		log.Print("AVISO: -permitir-privados ligado — checagens podem alcançar a rede interna (SSRF). Use só localmente.")
	}

	ctx, parar := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer parar()
	verificador := novoVerificador(*permitirPrivados)
	go rodarAgendador(ctx, loja, verificador)

	srv := &servidor{loja: loja, verificador: verificador}
	httpServer := &http.Server{
		Addr:              fmt.Sprintf("127.0.0.1:%d", *porta),
		Handler:           srv.rotas(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	go func() {
		<-ctx.Done()
		desligarCtx, cancelar := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancelar()
		_ = httpServer.Shutdown(desligarCtx)
	}()
	log.Printf("Painel da Estação no ar: http://127.0.0.1:%d (dados em %s)", *porta, *caminhoDados)
	if err := httpServer.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
}
