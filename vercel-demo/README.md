# Monitor de Uptime — demo online na Vercel

A versão de verdade do projeto é o binário Go local (pasta acima):
agendador interno, `dados.json` na tua máquina, vigia enquanto o
processo estiver de pé. Esta pasta é a **demo online** na Vercel,
montada sem fingir que serverless é processo 24h.

## Como funciona de verdade

| Peça | Na demo online |
|---|---|
| Código | O mesmo Go do projeto (monitor + auth + anti-SSRF), gerado pra função serverless por `../scripts/gerar-demo-vercel.py` — sem lógica duplicada na mão |
| Checagem | **Real**, feita do servidor da Vercel, com as mesmas defesas anti-SSRF (IP privado/loopback/metadados bloqueados, DNS validado, redirect revalidado) |
| Banco | **Persistente**: Vercel Blob privado guardando o JSON de contas/sites/histórico, escrita condicional por ETag. Conta e histórico sobrevivem a reload e a cold start |
| Relógio | **Externo**: cron-job.org (grátis, 1×/min) chama `GET /api/cron/checar`; Vercel Schedules (beta, ~15 min no Hobby) de reserva. Sem ninguém pingando, só checa no clique/ao abrir |
| Agendador interno | Não roda aqui — não há processo contínuo na Vercel. É exatamente por isso que o relógio é externo |

O endpoint `/api/cron/checar` só checa sites **vencidos** (respeita o
intervalo de cada um), em paralelo, com orçamento de ~25s (o
cron-job.org corta a execução em 30s), e devolve só contagens — nome
e URL de site de ninguém vazam pra quem chama. Dá pra trancar com a
variável `CRON_SECRET` (aí o cron precisa mandar
`Authorization: Bearer <segredo>`); sem ela, o estrago máximo de
chamar à toa é disparar checagens que já estavam vencidas, com limite
de requisições por IP.

`GET /api/status` mostra a última rodada automática, quem chamou
(cron-job.org / reserva / manual) e onde o banco está — o banner da
demo lê isso e conta a verdade na tela.

## Passo que depende de conta (relógio de minuto em minuto)

O cron-job.org é grátis e faz 1 execução/minuto, mas exige conta —
isso só o dono faz:

1. Cria conta grátis em https://cron-job.org (e-mail + senha).
2. **Create cronjob**: título `monitor-uptime`, URL
   `https://monitor-uptime-sites.vercel.app/api/cron/checar`,
   schedule **Every 1 minute** (ou cron `* * * * *`).
3. Salva e ativa. Pronto — o banner da demo passa a mostrar
   "Relógio ativo … via cron-job.org".

Enquanto isso não é feito, a reserva da Vercel Schedules pinga a cada
~15 min e a checagem manual/ao abrir funciona normalmente. Nada aqui
finge vigia de minuto em minuto antes do relógio existir, tá ligado?

## Estrutura / como regenerar

```
vercel-demo/
├── api/index.go        # GERADO — não editar na mão
├── fonte-extra.go.txt  # Handler + Blob + cron (fonte do gerador)
├── public/             # front da demo (banner do relógio etc.)
├── go.mod / vercel.json
└── README.md           # este arquivo
```

Mudou o monitor local ou a fonte-extra? Roda
`python3 scripts/gerar-demo-vercel.py` na raiz do projeto e redeploya.
Teste local da função: `cd vercel-demo && go test ./...` (sem
`BLOB_READ_WRITE_TOKEN`, o banco cai pra arquivo em `/tmp`).
