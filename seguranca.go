package main

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Proteção anti-SSRF: o monitor só fala com endereços públicos, salvo se a
// flag -permitir-privados for ligada explicitamente (desenvolvimento local).

var faixasBloqueadas []*net.IPNet

func init() {
	for _, cidr := range []string{
		"0.0.0.0/8", "10.0.0.0/8", "100.64.0.0/10", "127.0.0.0/8",
		"169.254.0.0/16", "172.16.0.0/12", "192.0.0.0/24", "192.0.2.0/24",
		"192.88.99.0/24", "192.168.0.0/16", "198.18.0.0/15",
		"198.51.100.0/24", "203.0.113.0/24", "224.0.0.0/4", "240.0.0.0/4",
		"255.255.255.255/32",
		"::1/128", "64:ff9b::/96", "100::/64", "2001::/32", "2001:db8::/32",
		"fc00::/7", "fe80::/10", "ff00::/8",
	} {
		_, rede, err := net.ParseCIDR(cidr)
		if err != nil {
			panic(err)
		}
		faixasBloqueadas = append(faixasBloqueadas, rede)
	}
}

// ipBloqueado diz se o IP não pode ser alvo de checagem.
func ipBloqueado(ip net.IP) bool {
	if ip == nil || ip.IsUnspecified() || ip.IsLoopback() || ip.IsPrivate() ||
		ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsMulticast() {
		return true
	}
	for _, rede := range faixasBloqueadas {
		if rede.Contains(ip) {
			return true
		}
	}
	return false
}

var nomesLocais = map[string]bool{
	"localhost": true, "localdomain": true,
}

// validarURL confere esquema, host e credenciais. Não resolve DNS: quem
// barra IP interno na conexão é o dialer (vale também para redirect).
func validarURL(bruta string, permitirPrivados bool) (*url.URL, error) {
	bruta = strings.TrimSpace(bruta)
	if bruta == "" {
		return nil, errors.New("URL vazia")
	}
	if len(bruta) > 2048 {
		return nil, errors.New("URL longa demais (máx. 2048 caracteres)")
	}
	u, err := url.Parse(bruta)
	if err != nil {
		return nil, fmt.Errorf("URL inválida: %v", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, errors.New("só são aceitas URLs http:// ou https://")
	}
	if u.User != nil {
		return nil, errors.New("URL com usuário/senha embutidos não é aceita")
	}
	host := u.Hostname()
	if host == "" {
		return nil, errors.New("URL sem host")
	}
	if strings.ContainsAny(host, " \t\r\n") {
		return nil, errors.New("host com espaços")
	}
	if porta := u.Port(); porta != "" {
		n, err := strconv.Atoi(porta)
		if err != nil || n < 1 || n > 65535 {
			return nil, errors.New("porta inválida")
		}
	}
	if !permitirPrivados {
		lower := strings.ToLower(strings.TrimSuffix(host, "."))
		if nomesLocais[lower] || strings.HasSuffix(lower, ".localhost") ||
			strings.HasSuffix(lower, ".local") || strings.HasSuffix(lower, ".internal") {
			return nil, fmt.Errorf("host local/interno bloqueado: %s", host)
		}
		if ip := net.ParseIP(host); ip != nil && ipBloqueado(ip) {
			return nil, fmt.Errorf("IP privado/reservado bloqueado: %s", host)
		}
	}
	return u, nil
}

// dialerSeguro resolve o host, valida TODOS os IPs e conecta direto num IP
// validado. Isso fecha a janela de DNS-rebinding (resolver de novo na hora
// de conectar poderia devolver um IP interno).
type dialerSeguro struct {
	permitirPrivados bool
	resolver         *net.Resolver
	dialer           *net.Dialer
}

func novoDialerSeguro(permitirPrivados bool) *dialerSeguro {
	return &dialerSeguro{
		permitirPrivados: permitirPrivados,
		resolver:         net.DefaultResolver,
		dialer:           &net.Dialer{Timeout: 10 * time.Second},
	}
}

func (d *dialerSeguro) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	host, porta, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	var ips []net.IP
	if ip := net.ParseIP(host); ip != nil {
		ips = []net.IP{ip}
	} else {
		resolvidos, err := d.resolver.LookupIP(ctx, "ip", host)
		if err != nil {
			return nil, fmt.Errorf("não resolveu %s: %w", host, err)
		}
		ips = resolvidos
	}
	if len(ips) == 0 {
		return nil, fmt.Errorf("nenhum IP para %s", host)
	}
	if !d.permitirPrivados {
		for _, ip := range ips {
			if ipBloqueado(ip) {
				return nil, fmt.Errorf("SSRF bloqueado: %s resolve para IP interno %s", host, ip)
			}
		}
	}
	var ultimoErr error
	for _, ip := range ips {
		conn, err := d.dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), porta))
		if err == nil {
			return conn, nil
		}
		ultimoErr = err
	}
	return nil, ultimoErr
}

// clienteSeguro monta o http.Client das checagens: dialer validado, TLS com
// SNI do host original (a conexão vai pro IP, o certificado é do nome) e
// redirecionamentos revalidados um a um.
func clienteSeguro(permitirPrivados bool, timeout time.Duration) *http.Client {
	d := novoDialerSeguro(permitirPrivados)
	transporte := &http.Transport{
		DialContext:           d.DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          10,
		IdleConnTimeout:       30 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: time.Second,
		TLSClientConfig:       &tls.Config{MinVersion: tls.VersionTLS12},
	}
	return &http.Client{
		Timeout:   timeout,
		Transport: transporte,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return errors.New("redirecionamentos demais (máx. 5)")
			}
			if _, err := validarURL(req.URL.String(), permitirPrivados); err != nil {
				return fmt.Errorf("redirecionamento bloqueado: %w", err)
			}
			return nil
		},
	}
}
