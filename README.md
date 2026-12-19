# Monitor de Uptime de Sites — Painel da Estação

Você cadastra os sites que quer acompanhar e o painel mostra, num quadro de partidas de estação antiga, quem está **no ar** (sinal verde), quem está **atrasado** (âmbar, respondeu devagar) e quem **não chegou** (vermelho, fora do ar, com faixa de alerta no topo). Cada site tem histórico das últimas 200 checagens, percentual de uptime, latência e o motivo da falha.

Feito em **Go, só com a biblioteca padrão**, sem nenhuma dependência externa. O front vai embutido no binário (`embed`), os dados ficam num `dados.json` local e o servidor escuta só em `127.0.0.1`.

## Bilheteria: conta e isolamento

Criar conta e entrar fica na bilheteria da estação. A senha é guardada só como hash **PBKDF2-HMAC-SHA256 com salt** no `dados.json`. A sessão vai em cookie `HttpOnly` + `SameSite=Lax` (no disco fica só o SHA-256 do token, com validade de 7 dias), e mutação com `Origin` estranha é recusada (CSRF). **Cada conta só vê os próprios sites**: editar, excluir ou checar site de outra conta responde 404, e a mesma URL pode existir em contas diferentes. Conta nova nasce com os 3 exemplos dela (dá pra desligar com `-sem-exemplos`), e a primeira conta de um `dados.json` antigo adota os sites que já existiam. Sem serviço pago ou externo.

## Demo online × uso local (relógio externo + banco persistente)

Tem **demo online na Vercel** (link no portfólio, detalhes em [`vercel-demo/README.md`](vercel-demo/README.md)). Como serverless não tem processo rodando 24h, a demo funciona assim:

- **Checagem real** do servidor, com as mesmas proteções anti-SSRF
- **Banco persistente** no Vercel Blob privado (contas, sites e histórico sobrevivem a reload e cold start)
- **Relógio externo gratuito** (cron-job.org, 1×/min) chamando `/api/cron/checar`, que só checa os sites vencidos; o Vercel Schedules (~15 min) fica de reserva. O banner da demo mostra quando foi a última rodada e quem chamou. Se o relógio ainda não foi configurado, ele avisa isso em vez de fingir que a vigia é contínua.

Rodando **local**, como abaixo, o agendador é interno e o banco é o `dados.json` na sua máquina: máquina desligada, ninguém vigiando. Cada modelo com o seu relógio.

## Como rodar

Pré-requisito: [Go](https://go.dev/dl/) 1.22 ou mais novo.

```bash
go run .                 # sobe em http://127.0.0.1:8080
go run . -porta 9000     # outra porta
go run . -sem-exemplos   # primeira execução sem sites de exemplo
```

Ou compile o executável:

```bash
go build -o monitor-uptime-sites .
./monitor-uptime-sites   # no Windows: monitor-uptime-sites.exe
```

Ao criar sua conta, ele cadastra 3 exemplos pra você (Example.com, Wikipédia e um site fictício fora do ar, pra ver o alerta). É só excluir os que não quiser. As checagens automáticas rodam em segundo plano conforme o intervalo de cada site, e o botão **Checar** força uma na hora.

## O que dá pra configurar por site

| Campo | O que faz |
|---|---|
| Nome | Como aparece no quadro |
| URL | Só `http://` ou `https://`, endereço público |
| Intervalo | De quanto em quanto tempo checar (10s a 24h) |
| Timeout | Quanto esperar antes de considerar fora (1s a 60s) |
| Códigos aceitos | `200-399`, ou lista tipo `200,301,404` |
| Palavra-chave | Texto que precisa aparecer na página (opcional) — pega o caso "respondeu 200 mas é página de manutenção" |
| Ativo/Pausado | Pausa sem excluir |

Estados: **No ar** · **Atrasado** (respondeu, mas levou 2s ou mais) · **Fora do ar** (erro de rede, timeout, código fora do aceito ou palavra-chave ausente) · **Aguardando** (nunca checou) · **Pausado**.

## Segurança: SSRF levado a sério

Um monitor de uptime faz requisições pras URLs que o usuário cadastra, e isso é exatamente a receita de SSRF (usar o servidor pra atacar a rede interna). As defesas aqui:

- Só `http`/`https`; URL com usuário e senha embutidos é recusada
- IPs privados, loopback, link-local (incluindo `169.254.169.254`, o endereço de metadados de nuvem), multicast, CGNAT e faixas reservadas são **bloqueados por padrão**, incluindo `localhost`, `*.local` e `*.internal`
- A conexão é feita **direto no IP já validado**, sem resolver o DNS de novo. Isso fecha a brecha de DNS-rebinding, em que o nome resolve público na validação e interno na conexão. O TLS mantém o SNI e o certificado do nome original
- Cada redirecionamento é revalidado (máximo de 5) e o corpo lido é limitado a 64 KB, só o suficiente pra palavra-chave
- O painel escuta só em `127.0.0.1` e manda CSP, `nosniff` e `DENY`

Existe a flag `-permitir-privados` pra desenvolvimento local, pra checar um `localhost:3000` seu, por exemplo. **Ela abre a brecha de SSRF de propósito**: use só na sua máquina e nunca exponha esse servidor.

## API

| Método | Rota | O que faz |
|---|---|---|
| `POST` | `/api/auth/registrar` | Cria conta (nome, e-mail, senha) e entra |
| `POST` | `/api/auth/login` | Entra |
| `POST` | `/api/auth/logout` | Sai (mata a sessão) |
| `GET` | `/api/auth/eu` | Quem está logado |
| `GET` | `/api/sites` | Lista sites com estatísticas e histórico |
| `POST` | `/api/sites` | Cadastra (JSON) e já dispara a 1ª checagem |
| `PUT` | `/api/sites/{id}` | Edita |
| `DELETE` | `/api/sites/{id}` | Exclui |
| `POST` | `/api/sites/{id}/checar` | Checa agora e devolve o resumo |
| `GET` | `/api/resumo` | Contagem por estado |

## Como testar

```bash
go test ./...   # testes (auth/isolamento inclusos)
go vet ./...
```

Cobertura: validação de URL (esquemas, credenciais, hosts locais, IPs privados e reservados v4 e v6), dialer anti-SSRF, redirect pra endereço interno, códigos aceitos (faixa e lista), estatísticas (uptime, latência média ignorando falhas, falhas seguidas, "fora desde"), agendamento, checagem real contra servidor de teste (sucesso, palavra-chave, status errado, redirect, loop de redirect, timeout, porta fechada), CRUD, persistência com escrita atômica, histórico limitado a 200 e a API HTTP inteira, incluindo a recusa de SSRF pela API.

## Limites

- Local: máquina desligada significa ninguém vigiando. Online, na demo, quem vigia é o relógio externo; sem ele chamando, só tem checagem manual. Nos dois casos, o alerta é visual no painel, sem e-mail ou WhatsApp.
- O uptime % é calculado sobre as checagens guardadas (últimas 200 por site), não é um SLA auditável.
- A checagem é um GET simples: site que exige login ou JS pra "estar no ar" pode parecer fora, ou dentro, sem estar.
