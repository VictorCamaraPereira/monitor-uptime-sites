package main

// Autenticação local (sem serviço externo): conta com e-mail + senha,
// senha guardada só como hash PBKDF2-HMAC-SHA256 com salt aleatório,
// sessão por cookie HttpOnly com token aleatório — no disco fica só o
// SHA-256 do token. Cada usuário só enxerga os próprios sites.

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/mail"
	"strconv"
	"strings"
	"time"
)

const (
	cookieSessao    = "sessao_uptime"
	duracaoSessao   = 7 * 24 * time.Hour
	iteracoesPBKDF2 = 210_000
)

type Usuario struct {
	ID        string    `json:"id"`
	Nome      string    `json:"nome"`
	Email     string    `json:"email"`
	SenhaHash string    `json:"senhaHash"` // nunca a senha em texto puro
	CriadoEm  time.Time `json:"criadoEm"`
}

// UsuarioPublico é o que a API devolve (sem hash nenhum).
type UsuarioPublico struct {
	ID    string `json:"id"`
	Nome  string `json:"nome"`
	Email string `json:"email"`
}

func (u Usuario) publico() UsuarioPublico {
	return UsuarioPublico{ID: u.ID, Nome: u.Nome, Email: u.Email}
}

type Sessao struct {
	TokenHash string    `json:"tokenHash"` // SHA-256 do token; o token cru só vive no cookie
	UsuarioID string    `json:"usuarioId"`
	ExpiraEm  time.Time `json:"expiraEm"`
}

var (
	errEmailEmUso     = errors.New("esse e-mail já tem conta — faz login, mano")
	errCredenciais    = errors.New("e-mail ou senha incorretos")
	errNaoAutenticado = errors.New("precisa entrar na conta primeiro")
	errDadosInvalidos = errors.New("confere nome, e-mail e senha (mín. 8 caracteres)")
)

// pbkdf2SHA256 implementa PBKDF2-HMAC-SHA256 só com a stdlib (o pacote
// crypto/pbkdf2 só entrou no Go 1.24 e o projeto mira Go 1.22+).
func pbkdf2SHA256(senha, salt []byte, iteracoes, tamanho int) []byte {
	mac := hmac.New(sha256.New, senha)
	hashLen := mac.Size()
	blocos := (tamanho + hashLen - 1) / hashLen
	var dk []byte
	for bloco := 1; bloco <= blocos; bloco++ {
		mac.Reset()
		mac.Write(salt)
		var num [4]byte
		binary.BigEndian.PutUint32(num[:], uint32(bloco))
		mac.Write(num[:])
		u := mac.Sum(nil)
		t := append([]byte(nil), u...)
		for i := 1; i < iteracoes; i++ {
			mac.Reset()
			mac.Write(u)
			u = mac.Sum(nil)
			for j := range t {
				t[j] ^= u[j]
			}
		}
		dk = append(dk, t...)
	}
	return dk[:tamanho]
}

func hashSenha(senha string) (string, error) {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	dk := pbkdf2SHA256([]byte(senha), salt, iteracoesPBKDF2, 32)
	return fmt.Sprintf("pbkdf2-sha256$%d$%s$%s", iteracoesPBKDF2,
		base64.RawStdEncoding.EncodeToString(salt),
		base64.RawStdEncoding.EncodeToString(dk)), nil
}

func verificarSenha(senha, guardado string) bool {
	partes := strings.Split(guardado, "$")
	if len(partes) != 4 || partes[0] != "pbkdf2-sha256" {
		return false
	}
	iteracoes, err := strconv.Atoi(partes[1])
	if err != nil || iteracoes < 1 || iteracoes > 2_000_000 {
		return false
	}
	salt, err1 := base64.RawStdEncoding.DecodeString(partes[2])
	esperado, err2 := base64.RawStdEncoding.DecodeString(partes[3])
	if err1 != nil || err2 != nil || len(esperado) == 0 {
		return false
	}
	dk := pbkdf2SHA256([]byte(senha), salt, iteracoes, len(esperado))
	return subtle.ConstantTimeCompare(dk, esperado) == 1
}

// Hash descartável pra login com e-mail inexistente gastar o mesmo tempo
// (não entrega se a conta existe pelo relógio).
var hashDescartavel, _ = hashSenha("senha-descartavel-que-ninguem-usa")

func normalizarEmail(email string) (string, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	endereco, err := mail.ParseAddress(email)
	if err != nil || endereco.Address != email || !strings.Contains(email, ".") {
		return "", errDadosInvalidos
	}
	return email, nil
}

func validarCadastro(nome, email, senha string) (string, string, error) {
	nome = strings.TrimSpace(nome)
	if len([]rune(nome)) < 2 || len([]rune(nome)) > 80 {
		return "", "", errDadosInvalidos
	}
	emailOK, err := normalizarEmail(email)
	if err != nil {
		return "", "", err
	}
	if len(senha) < 8 || len(senha) > 256 {
		return "", "", errDadosInvalidos
	}
	return nome, emailOK, nil
}

func hashToken(token string) string {
	soma := sha256.Sum256([]byte(token))
	return hex.EncodeToString(soma[:])
}

// registrarUsuario cria a conta e já abre sessão. A primeira conta de um
// dados.json antigo (sites sem dono) adota esses sites; conta nova sem
// adoção recebe os exemplos (se semearAoCriar estiver ligado).
func (l *loja) registrarUsuario(nome, email, senha string) (Usuario, string, error) {
	nome, email, err := validarCadastro(nome, email, senha)
	if err != nil {
		return Usuario{}, "", err
	}
	hash, err := hashSenha(senha)
	if err != nil {
		return Usuario{}, "", err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, u := range l.usuarios {
		if u.Email == email {
			return Usuario{}, "", errEmailEmUso
		}
	}
	primeiraConta := len(l.usuarios) == 0
	usuario := Usuario{
		ID: novoID() + novoID(), Nome: nome, Email: email,
		SenhaHash: hash, CriadoEm: time.Now(),
	}
	l.usuarios = append(l.usuarios, usuario)
	adotou := false
	if primeiraConta {
		for i := range l.sites {
			if l.sites[i].DonoID == "" {
				l.sites[i].DonoID = usuario.ID
				adotou = true
			}
		}
	}
	if !adotou && l.semearAoCriar {
		l.semearExemplosLocked(usuario.ID)
	}
	token, err := l.novaSessaoLocked(usuario.ID)
	if err != nil {
		l.usuarios = l.usuarios[:len(l.usuarios)-1]
		return Usuario{}, "", err
	}
	if err := l.salvarLocked(); err != nil {
		return Usuario{}, "", err
	}
	return usuario, token, nil
}

func (l *loja) autenticar(email, senha string) (Usuario, string, error) {
	email, err := normalizarEmail(email)
	if err != nil {
		verificarSenha(senha, hashDescartavel)
		return Usuario{}, "", errCredenciais
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, u := range l.usuarios {
		if u.Email == email {
			if !verificarSenha(senha, u.SenhaHash) {
				return Usuario{}, "", errCredenciais
			}
			token, err := l.novaSessaoLocked(u.ID)
			if err != nil {
				return Usuario{}, "", err
			}
			if err := l.salvarLocked(); err != nil {
				return Usuario{}, "", err
			}
			return u, token, nil
		}
	}
	verificarSenha(senha, hashDescartavel)
	return Usuario{}, "", errCredenciais
}

func (l *loja) novaSessaoLocked(usuarioID string) (string, error) {
	bruto := make([]byte, 32)
	if _, err := rand.Read(bruto); err != nil {
		return "", err
	}
	token := base64.RawURLEncoding.EncodeToString(bruto)
	l.sessoes = append(l.sessoes, Sessao{
		TokenHash: hashToken(token), UsuarioID: usuarioID,
		ExpiraEm: time.Now().Add(duracaoSessao),
	})
	return token, nil
}

func (l *loja) usuarioDaSessao(token string) (Usuario, bool) {
	if token == "" {
		return Usuario{}, false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	hash := hashToken(token)
	agora := time.Now()
	for _, s := range l.sessoes {
		if subtle.ConstantTimeCompare([]byte(s.TokenHash), []byte(hash)) == 1 {
			if agora.After(s.ExpiraEm) {
				return Usuario{}, false
			}
			for _, u := range l.usuarios {
				if u.ID == s.UsuarioID {
					return u, true
				}
			}
			return Usuario{}, false
		}
	}
	return Usuario{}, false
}

func (l *loja) encerrarSessao(token string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	hash := hashToken(token)
	restantes := l.sessoes[:0]
	for _, s := range l.sessoes {
		if s.TokenHash != hash {
			restantes = append(restantes, s)
		}
	}
	l.sessoes = restantes
	_ = l.salvarLocked()
}

func gravarCookieSessao(w http.ResponseWriter, r *http.Request, token string) {
	http.SetCookie(w, &http.Cookie{
		Name: cookieSessao, Value: token, Path: "/",
		MaxAge: int(duracaoSessao.Seconds()), HttpOnly: true,
		SameSite: http.SameSiteLaxMode, Secure: r.TLS != nil,
	})
}

func apagarCookieSessao(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name: cookieSessao, Value: "", Path: "/", MaxAge: -1,
		HttpOnly: true, SameSite: http.SameSiteLaxMode, Secure: r.TLS != nil,
	})
}
