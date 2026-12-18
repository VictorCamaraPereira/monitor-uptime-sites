package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	maxHistorico    = 200
	limiarLentoMs   = 2000
	intervaloMinSeg = 10
	intervaloMaxSeg = 86400
	timeoutMinSeg   = 1
	timeoutMaxSeg   = 60
	maxCorpoBytes   = 64 * 1024
	maxSites        = 100
)

type Checagem struct {
	Em         time.Time `json:"em"`
	NoAr       bool      `json:"noAr"`
	StatusHTTP int       `json:"statusHttp,omitempty"`
	LatenciaMs int64     `json:"latenciaMs"`
	Erro       string    `json:"erro,omitempty"`
}

type Site struct {
	ID             string     `json:"id"`
	Nome           string     `json:"nome"`
	URL            string     `json:"url"`
	IntervaloSeg   int        `json:"intervaloSeg"`
	TimeoutSeg     int        `json:"timeoutSeg"`
	CodigosAceitos string     `json:"codigosAceitos"` // ex.: "200-399" ou "200,301"
	PalavraChave   string     `json:"palavraChave,omitempty"`
	Ativo          bool       `json:"ativo"`
	CriadoEm       time.Time  `json:"criadoEm"`
	Historico      []Checagem `json:"historico"`
	// DonoID: conta dona do site. Vazio = dado antigo, adotado pela 1ª conta.
	DonoID string `json:"donoId,omitempty"`
}

// Resumo é o que a API devolve: site + estatísticas calculadas.
type Resumo struct {
	Site
	Estado            string     `json:"estado"` // no-ar | lento | fora | aguardando | pausado
	UptimePct         *float64   `json:"uptimePct"`
	LatenciaMediaMs   *float64   `json:"latenciaMediaMs"`
	UltimaChecagem    *Checagem  `json:"ultimaChecagem"`
	FalhasSeguidas    int        `json:"falhasSeguidas"`
	ForaDesde         *time.Time `json:"foraDesde,omitempty"`
	ProximaChecagemEm *time.Time `json:"proximaChecagemEm,omitempty"`
}

func novoID() string {
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		return strconv.FormatInt(time.Now().UnixNano(), 36)
	}
	return hex.EncodeToString(b)
}

// codigoAceito interpreta "200-399", "200,301,404" ou mistura dos dois.
func codigoAceito(spec string, codigo int) bool {
	spec = strings.TrimSpace(spec)
	if spec == "" {
		spec = "200-399"
	}
	for _, parte := range strings.Split(spec, ",") {
		parte = strings.TrimSpace(parte)
		if strings.Contains(parte, "-") {
			limites := strings.SplitN(parte, "-", 2)
			ini, err1 := strconv.Atoi(strings.TrimSpace(limites[0]))
			fim, err2 := strconv.Atoi(strings.TrimSpace(limites[1]))
			if err1 == nil && err2 == nil && codigo >= ini && codigo <= fim {
				return true
			}
		} else if n, err := strconv.Atoi(parte); err == nil && n == codigo {
			return true
		}
	}
	return false
}

func validarSpecCodigos(spec string) error {
	spec = strings.TrimSpace(spec)
	if spec == "" {
		return nil
	}
	for _, parte := range strings.Split(spec, ",") {
		parte = strings.TrimSpace(parte)
		if parte == "" {
			return errors.New("códigos aceitos: item vazio")
		}
		if strings.Contains(parte, "-") {
			limites := strings.SplitN(parte, "-", 2)
			ini, err1 := strconv.Atoi(strings.TrimSpace(limites[0]))
			fim, err2 := strconv.Atoi(strings.TrimSpace(limites[1]))
			if err1 != nil || err2 != nil || ini < 100 || fim > 599 || ini > fim {
				return fmt.Errorf("faixa de códigos inválida: %q", parte)
			}
		} else {
			n, err := strconv.Atoi(parte)
			if err != nil || n < 100 || n > 599 {
				return fmt.Errorf("código HTTP inválido: %q", parte)
			}
		}
	}
	return nil
}

// normalizar valida e preenche padrões de um site vindo da API.
func (s *Site) normalizar(permitirPrivados bool) error {
	s.Nome = strings.TrimSpace(s.Nome)
	s.URL = strings.TrimSpace(s.URL)
	s.PalavraChave = strings.TrimSpace(s.PalavraChave)
	if s.Nome == "" {
		return errors.New("nome é obrigatório")
	}
	if len([]rune(s.Nome)) > 80 {
		return errors.New("nome longo demais (máx. 80 caracteres)")
	}
	u, err := validarURL(s.URL, permitirPrivados)
	if err != nil {
		return err
	}
	s.URL = u.String()
	if s.IntervaloSeg == 0 {
		s.IntervaloSeg = 60
	}
	if s.IntervaloSeg < intervaloMinSeg || s.IntervaloSeg > intervaloMaxSeg {
		return fmt.Errorf("intervalo deve ficar entre %d e %d segundos", intervaloMinSeg, intervaloMaxSeg)
	}
	if s.TimeoutSeg == 0 {
		s.TimeoutSeg = 10
	}
	if s.TimeoutSeg < timeoutMinSeg || s.TimeoutSeg > timeoutMaxSeg {
		return fmt.Errorf("timeout deve ficar entre %d e %d segundos", timeoutMinSeg, timeoutMaxSeg)
	}
	if strings.TrimSpace(s.CodigosAceitos) == "" {
		s.CodigosAceitos = "200-399"
	}
	if err := validarSpecCodigos(s.CodigosAceitos); err != nil {
		return err
	}
	if len([]rune(s.PalavraChave)) > 120 {
		return errors.New("palavra-chave longa demais (máx. 120 caracteres)")
	}
	return nil
}

// --- Estatísticas ---

func resumir(s Site, agora time.Time) Resumo {
	r := Resumo{Site: s}
	if len(s.Historico) == 0 {
		r.Estado = "aguardando"
		if !s.Ativo {
			r.Estado = "pausado"
		}
		return r
	}
	ultima := s.Historico[len(s.Historico)-1]
	r.UltimaChecagem = &ultima
	noAr := 0
	var somaLat int64
	var qtdLat int
	for _, c := range s.Historico {
		if c.NoAr {
			noAr++
			somaLat += c.LatenciaMs
			qtdLat++
		}
	}
	up := float64(noAr) / float64(len(s.Historico)) * 100
	r.UptimePct = &up
	if qtdLat > 0 {
		media := float64(somaLat) / float64(qtdLat)
		r.LatenciaMediaMs = &media
	}
	for i := len(s.Historico) - 1; i >= 0 && !s.Historico[i].NoAr; i-- {
		r.FalhasSeguidas++
		desde := s.Historico[i].Em
		r.ForaDesde = &desde
	}
	if r.FalhasSeguidas == 0 {
		r.ForaDesde = nil
	}
	switch {
	case !s.Ativo:
		r.Estado = "pausado"
	case !ultima.NoAr:
		r.Estado = "fora"
	case ultima.LatenciaMs >= limiarLentoMs:
		r.Estado = "lento"
	default:
		r.Estado = "no-ar"
	}
	if s.Ativo {
		prox := ultima.Em.Add(time.Duration(s.IntervaloSeg) * time.Second)
		if prox.Before(agora) {
			prox = agora
		}
		r.ProximaChecagemEm = &prox
	}
	return r
}

// devidoParaChecagem: ativo e (nunca checou ou venceu o intervalo).
func devidoParaChecagem(s Site, agora time.Time) bool {
	if !s.Ativo {
		return false
	}
	if len(s.Historico) == 0 {
		return true
	}
	ultima := s.Historico[len(s.Historico)-1].Em
	return !agora.Before(ultima.Add(time.Duration(s.IntervaloSeg) * time.Second))
}

// --- Checagem HTTP ---

type verificador struct {
	permitirPrivados bool
	// clienteFactory permite injetar cliente nos testes.
	clienteFactory func(timeout time.Duration) *http.Client
}

func novoVerificador(permitirPrivados bool) *verificador {
	return &verificador{
		permitirPrivados: permitirPrivados,
		clienteFactory: func(timeout time.Duration) *http.Client {
			return clienteSeguro(permitirPrivados, timeout)
		},
	}
}

func (v *verificador) checar(ctx context.Context, s Site) Checagem {
	inicio := time.Now()
	c := Checagem{Em: inicio}
	if _, err := validarURL(s.URL, v.permitirPrivados); err != nil {
		c.Erro = err.Error()
		c.LatenciaMs = time.Since(inicio).Milliseconds()
		return c
	}
	timeout := time.Duration(s.TimeoutSeg) * time.Second
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	ctx, cancelar := context.WithTimeout(ctx, timeout)
	defer cancelar()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.URL, nil)
	if err != nil {
		c.Erro = err.Error()
		return c
	}
	req.Header.Set("User-Agent", "MonitorUptime/1.0 (portfolio Victor)")
	req.Header.Set("Accept", "text/html,application/xhtml+xml,*/*;q=0.8")
	resp, err := v.clienteFactory(timeout).Do(req)
	c.LatenciaMs = time.Since(inicio).Milliseconds()
	if err != nil {
		c.Erro = resumirErro(err)
		return c
	}
	defer resp.Body.Close()
	c.StatusHTTP = resp.StatusCode
	corpo, _ := io.ReadAll(io.LimitReader(resp.Body, maxCorpoBytes))
	if !codigoAceito(s.CodigosAceitos, resp.StatusCode) {
		c.Erro = fmt.Sprintf("HTTP %d fora dos códigos aceitos (%s)", resp.StatusCode, s.CodigosAceitos)
		return c
	}
	if s.PalavraChave != "" && !strings.Contains(strings.ToLower(string(corpo)), strings.ToLower(s.PalavraChave)) {
		c.Erro = fmt.Sprintf("palavra-chave %q não apareceu na página", s.PalavraChave)
		return c
	}
	c.NoAr = true
	return c
}

func resumirErro(err error) string {
	msg := err.Error()
	// Tira o prefixo verboso do net/http ("Get \"url\": ...").
	if i := strings.Index(msg, ": "); i >= 0 && strings.HasPrefix(msg, "Get ") {
		msg = msg[i+2:]
	}
	if len(msg) > 240 {
		msg = msg[:240] + "…"
	}
	return msg
}

// --- Persistência ---

type loja struct {
	mu               sync.Mutex
	caminho          string
	permitirPrivados bool
	sites            []Site
	usuarios         []Usuario
	sessoes          []Sessao
	// semearAoCriar: conta nova já nasce com os sites de exemplo.
	semearAoCriar bool
}

type arquivoDados struct {
	Sites    []Site    `json:"sites"`
	Usuarios []Usuario `json:"usuarios,omitempty"`
	Sessoes  []Sessao  `json:"sessoes,omitempty"`
}

func abrirLoja(caminho string, permitirPrivados bool) (*loja, error) {
	l := &loja{caminho: caminho, permitirPrivados: permitirPrivados}
	dados, err := os.ReadFile(caminho)
	if errors.Is(err, os.ErrNotExist) {
		return l, nil
	}
	if err != nil {
		return nil, err
	}
	if len(strings.TrimSpace(string(dados))) == 0 {
		return l, nil
	}
	var arq arquivoDados
	if err := json.Unmarshal(dados, &arq); err != nil {
		return nil, fmt.Errorf("arquivo de dados corrompido (%s): %w", caminho, err)
	}
	l.sites = arq.Sites
	l.usuarios = arq.Usuarios
	agora := time.Now()
	for _, sessao := range arq.Sessoes {
		if agora.Before(sessao.ExpiraEm) {
			l.sessoes = append(l.sessoes, sessao)
		}
	}
	return l, nil
}

// salvarLocked grava com escrita atômica (tmp + rename). Chamar com mu travado.
func (l *loja) salvarLocked() error {
	if l.caminho == "" {
		return nil // modo memória (testes)
	}
	dados, err := json.MarshalIndent(arquivoDados{Sites: l.sites, Usuarios: l.usuarios, Sessoes: l.sessoes}, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(l.caminho)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".dados-*.tmp")
	if err != nil {
		return err
	}
	nomeTmp := tmp.Name()
	if _, err := tmp.Write(dados); err != nil {
		tmp.Close()
		os.Remove(nomeTmp)
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(nomeTmp)
		return err
	}
	return os.Rename(nomeTmp, l.caminho)
}

// listar mantém a assinatura antiga (testes da loja / dados sem dono).
func (l *loja) listar() []Resumo { return l.listarDe("") }

// listarDe: só os sites da conta — isolamento é aqui, não na tela.
func (l *loja) listarDe(donoID string) []Resumo {
	l.mu.Lock()
	defer l.mu.Unlock()
	agora := time.Now()
	resumos := make([]Resumo, 0, len(l.sites))
	for _, s := range l.sites {
		if s.DonoID == donoID {
			resumos = append(resumos, resumir(clonarSite(s), agora))
		}
	}
	sort.SliceStable(resumos, func(i, j int) bool {
		ordem := map[string]int{"fora": 0, "lento": 1, "aguardando": 2, "no-ar": 3, "pausado": 4}
		if ordem[resumos[i].Estado] != ordem[resumos[j].Estado] {
			return ordem[resumos[i].Estado] < ordem[resumos[j].Estado]
		}
		return resumos[i].Nome < resumos[j].Nome
	})
	return resumos
}

func clonarSite(s Site) Site {
	copia := s
	copia.Historico = append([]Checagem(nil), s.Historico...)
	return copia
}

func (l *loja) buscar(id string) (Site, bool) { return l.buscarDe("", id) }

// buscarDe: site de outra conta é "não encontrado" (não vaza existência).
func (l *loja) buscarDe(donoID, id string) (Site, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, s := range l.sites {
		if s.ID == id && s.DonoID == donoID {
			return clonarSite(s), true
		}
	}
	return Site{}, false
}

var errNaoEncontrado = errors.New("site não encontrado")

func (l *loja) criar(s Site) (Site, error) { return l.criarDe("", s) }

func (l *loja) criarDe(donoID string, s Site) (Site, error) {
	if err := s.normalizar(l.permitirPrivados); err != nil {
		return Site{}, err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.criarLocked(donoID, s)
}

// criarLocked: chamar com mu travado (ex.: semear exemplos no cadastro).
func (l *loja) criarLocked(donoID string, s Site) (Site, error) {
	if err := s.normalizar(l.permitirPrivados); err != nil {
		return Site{}, err
	}
	daConta := 0
	for _, existente := range l.sites {
		if existente.DonoID == donoID {
			daConta++
			if strings.EqualFold(existente.URL, s.URL) {
				return Site{}, fmt.Errorf("essa URL já está cadastrada (%s)", existente.Nome)
			}
		}
	}
	if daConta >= maxSites {
		return Site{}, fmt.Errorf("limite de %d sites atingido", maxSites)
	}
	s.DonoID = donoID
	s.ID = novoID()
	s.CriadoEm = time.Now()
	s.Historico = []Checagem{}
	l.sites = append(l.sites, s)
	if err := l.salvarLocked(); err != nil {
		l.sites = l.sites[:len(l.sites)-1]
		return Site{}, err
	}
	return clonarSite(s), nil
}

func (l *loja) atualizar(id string, s Site) (Site, error) {
	return l.atualizarDe("", id, s)
}

func (l *loja) atualizarDe(donoID, id string, s Site) (Site, error) {
	if err := s.normalizar(l.permitirPrivados); err != nil {
		return Site{}, err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	for i := range l.sites {
		if l.sites[i].ID == id && l.sites[i].DonoID == donoID {
			for _, outro := range l.sites {
				if outro.ID != id && outro.DonoID == donoID && strings.EqualFold(outro.URL, s.URL) {
					return Site{}, fmt.Errorf("essa URL já está cadastrada (%s)", outro.Nome)
				}
			}
			s.ID = id
			s.DonoID = donoID
			s.CriadoEm = l.sites[i].CriadoEm
			s.Historico = l.sites[i].Historico
			anterior := l.sites[i]
			l.sites[i] = s
			if err := l.salvarLocked(); err != nil {
				l.sites[i] = anterior
				return Site{}, err
			}
			return clonarSite(s), nil
		}
	}
	return Site{}, errNaoEncontrado
}

func (l *loja) remover(id string) error { return l.removerDe("", id) }

func (l *loja) removerDe(donoID, id string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	for i := range l.sites {
		if l.sites[i].ID == id && l.sites[i].DonoID == donoID {
			anteriores := l.sites
			l.sites = append(append([]Site(nil), l.sites[:i]...), l.sites[i+1:]...)
			if err := l.salvarLocked(); err != nil {
				l.sites = anteriores
				return err
			}
			return nil
		}
	}
	return errNaoEncontrado
}

func (l *loja) registrarChecagem(id string, c Checagem) (Resumo, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for i := range l.sites {
		if l.sites[i].ID == id {
			l.sites[i].Historico = append(l.sites[i].Historico, c)
			if len(l.sites[i].Historico) > maxHistorico {
				l.sites[i].Historico = l.sites[i].Historico[len(l.sites[i].Historico)-maxHistorico:]
			}
			if err := l.salvarLocked(); err != nil {
				return Resumo{}, err
			}
			return resumir(clonarSite(l.sites[i]), time.Now()), nil
		}
	}
	return Resumo{}, errNaoEncontrado
}

func (l *loja) devidos(agora time.Time) []Site {
	l.mu.Lock()
	defer l.mu.Unlock()
	var devidos []Site
	for _, s := range l.sites {
		if devidoParaChecagem(s, agora) {
			devidos = append(devidos, clonarSite(s))
		}
	}
	return devidos
}

func (l *loja) vazio() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.sites) == 0
}

func (l *loja) semearExemplos() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.semearExemplosLocked("")
}

// semearExemplosDe: exemplos da conta nova (chamar com mu travado).
func (l *loja) semearExemplosLocked(donoID string) {
	exemplos := []Site{
		{Nome: "Example.com", URL: "https://example.com", IntervaloSeg: 60, TimeoutSeg: 10, CodigosAceitos: "200-399", PalavraChave: "Example Domain", Ativo: true},
		{Nome: "Wikipédia", URL: "https://pt.wikipedia.org", IntervaloSeg: 120, TimeoutSeg: 10, CodigosAceitos: "200-399", Ativo: true},
		{Nome: "Site fora do ar (exemplo)", URL: "https://site-que-nao-existe-exemplo.invalid", IntervaloSeg: 60, TimeoutSeg: 5, CodigosAceitos: "200-399", Ativo: true},
	}
	for _, e := range exemplos {
		_, _ = l.criarLocked(donoID, e)
	}
}

// --- Agendador ---

func rodarAgendador(ctx context.Context, l *loja, v *verificador) {
	semaforo := make(chan struct{}, 8)
	var wg sync.WaitGroup
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	disparar := func() {
		for _, s := range l.devidos(time.Now()) {
			wg.Add(1)
			go func(site Site) {
				defer wg.Done()
				select {
				case semaforo <- struct{}{}:
					defer func() { <-semaforo }()
				case <-ctx.Done():
					return
				}
				c := v.checar(ctx, site)
				_, _ = l.registrarChecagem(site.ID, c)
			}(s)
		}
	}
	disparar()
	for {
		select {
		case <-ctx.Done():
			wg.Wait()
			return
		case <-ticker.C:
			disparar()
		}
	}
}
