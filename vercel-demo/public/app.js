'use strict';
const linhas = document.getElementById('linhas');
const alerta = document.getElementById('alerta');
const mensagem = document.getElementById('mensagem');
const form = document.getElementById('form');
let editandoId = null;
let sitesCache = [];

const rotulos = {
  'no-ar': 'No ar', lento: 'Atrasado', fora: 'Fora do ar',
  aguardando: 'Aguardando', pausado: 'Pausado',
};

function escapar(texto) {
  return String(texto ?? '').replace(/[&<>"']/g, (c) => ({
    '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;',
  }[c]));
}

function semaforo(estado) {
  const acesa = { 'no-ar': 'on-verde', lento: 'on-ambar', fora: 'on-vermelho' }[estado] || '';
  const luz = (cor) => `<span class="luz ${acesa === 'on-' + cor ? acesa : ''}"></span>`;
  return `<span class="semaforo" aria-hidden="true">${luz('vermelho')}${luz('ambar')}${luz('verde')}</span>`;
}

function historicoHtml(historico) {
  if (!historico || historico.length === 0) return '<span>—</span>';
  const ultimas = historico.slice(-30);
  const barras = ultimas.map((c) => {
    const classe = !c.noAr ? 'falha' : (c.latenciaMs >= 2000 ? 'lenta' : '');
    const altura = Math.max(5, Math.min(22, 5 + c.latenciaMs / 120));
    const titulo = `${new Date(c.em).toLocaleString('pt-BR')} · ${c.noAr ? 'no ar' : 'fora'} · ${c.latenciaMs} ms${c.statusHttp ? ' · HTTP ' + c.statusHttp : ''}`;
    return `<span class="${classe}" style="height:${altura}px" title="${escapar(titulo)}"></span>`;
  }).join('');
  return `<div class="historico">${barras}</div>`;
}

function renderizar(sites) {
  sitesCache = sites;
  const fora = sites.filter((s) => s.estado === 'fora');
  if (fora.length > 0) {
    alerta.className = 'visivel';
    alerta.textContent = `⚠ Atenção, passageiros: ${fora.length} site(s) fora do ar — ${fora.map((s) => s.nome).join(', ')}.`;
  } else {
    alerta.className = '';
    alerta.textContent = '';
  }
  if (sites.length === 0) {
    linhas.innerHTML = '<tr><td colspan="7">Nenhuma linha cadastrada ainda. Use a ficha abaixo.</td></tr>';
    return;
  }
  linhas.innerHTML = sites.map((s) => {
    const ultima = s.ultimaChecagem;
    const atraso = ultima ? `${ultima.latenciaMs} ms` : '—';
    const pontualidade = s.uptimePct == null ? '—' : `${s.uptimePct.toFixed(1).replace('.', ',')}%`;
    const detalhe = ultima && !ultima.noAr && ultima.erro
      ? `<div class="erro">${escapar(ultima.erro)}</div>` : '';
    const desde = s.foraDesde
      ? `<div class="erro">fora desde ${new Date(s.foraDesde).toLocaleTimeString('pt-BR')} (${s.falhasSeguidas} falha(s) seguida(s))</div>` : '';
    return `<tr>
      <td>${semaforo(s.estado)}</td>
      <td><div class="destino">${escapar(s.nome)}</div><div class="url">${escapar(s.url)}</div>${detalhe}${desde}</td>
      <td><span class="estado ${s.estado}">${rotulos[s.estado] || s.estado}</span>
        ${ultima && ultima.statusHttp ? `<div class="url">HTTP ${ultima.statusHttp}</div>` : ''}</td>
      <td class="oculta-mobile">${atraso}</td>
      <td class="oculta-mobile">${pontualidade}</td>
      <td class="oculta-mobile">${historicoHtml(s.historico)}</td>
      <td class="acoes">
        <button data-acao="checar" data-id="${s.id}">Checar</button>
        <button data-acao="editar" data-id="${s.id}">Editar</button>
        <button data-acao="excluir" data-id="${s.id}" class="excluir">Excluir</button>
      </td>
    </tr>`;
  }).join('');
}

async function carregar() {
  try {
    const resp = await fetch('/api/sites');
    if (resp.status === 401) { sairDaEstacao(); return; }
    if (!resp.ok) throw new Error('HTTP ' + resp.status);
    const dados = await resp.json();
    renderizar(dados.sites || []);
  } catch (e) {
    linhas.innerHTML = `<tr><td colspan="7">Não consegui ler o quadro (${escapar(e.message)}).</td></tr>`;
  }
  document.getElementById('relogio').textContent =
    new Date().toLocaleTimeString('pt-BR');
}

function mostrarMensagem(texto, ok) {
  mensagem.textContent = texto;
  mensagem.className = ok ? 'ok-msg' : 'erro-msg';
}

form.addEventListener('submit', async (evento) => {
  evento.preventDefault();
  const dados = new FormData(form);
  const corpo = {
    nome: dados.get('nome'), url: dados.get('url'),
    intervaloSeg: Number(dados.get('intervaloSeg')),
    timeoutSeg: Number(dados.get('timeoutSeg')),
    codigosAceitos: dados.get('codigosAceitos'),
    palavraChave: dados.get('palavraChave'),
    ativo: dados.get('ativo') === 'true',
  };
  const url = editandoId ? `/api/sites/${editandoId}` : '/api/sites';
  try {
    const resp = await fetch(url, {
      method: editandoId ? 'PUT' : 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(corpo),
    });
    const resultado = await resp.json().catch(() => ({}));
    if (!resp.ok) throw new Error(resultado.erro || 'HTTP ' + resp.status);
    mostrarMensagem(editandoId ? 'Linha atualizada no quadro.' : 'Site cadastrado — primeira checagem a caminho.', true);
    cancelarEdicao();
    form.reset();
    form.intervaloSeg.value = 60; form.timeoutSeg.value = 10; form.codigosAceitos.value = '200-399';
    await carregar();
  } catch (e) {
    mostrarMensagem('Não deu: ' + e.message, false);
  }
});

function cancelarEdicao() {
  editandoId = null;
  document.getElementById('titulo-form').textContent = 'Nova linha no quadro';
  document.getElementById('botao-salvar').textContent = 'Cadastrar';
  document.getElementById('botao-cancelar').hidden = true;
}
document.getElementById('botao-cancelar').addEventListener('click', () => {
  cancelarEdicao(); form.reset();
});

linhas.addEventListener('click', async (evento) => {
  const botao = evento.target.closest('button[data-acao]');
  if (!botao) return;
  const { acao, id } = botao.dataset;
  const site = sitesCache.find((s) => s.id === id);
  if (acao === 'editar' && site) {
    editandoId = id;
    form.nome.value = site.nome; form.url.value = site.url;
    form.intervaloSeg.value = site.intervaloSeg; form.timeoutSeg.value = site.timeoutSeg;
    form.codigosAceitos.value = site.codigosAceitos;
    form.palavraChave.value = site.palavraChave || '';
    form.ativo.value = String(site.ativo);
    document.getElementById('titulo-form').textContent = 'Editando: ' + site.nome;
    document.getElementById('botao-salvar').textContent = 'Salvar';
    document.getElementById('botao-cancelar').hidden = false;
    form.scrollIntoView({ behavior: 'smooth' });
    return;
  }
  if (acao === 'excluir') {
    if (!confirm(`Excluir "${site ? site.nome : id}" do quadro?`)) return;
    await fetch(`/api/sites/${id}`, { method: 'DELETE' });
    await carregar();
    return;
  }
  if (acao === 'checar') {
    botao.disabled = true; botao.textContent = 'Checando…';
    try {
      await fetch(`/api/sites/${id}/checar`, { method: 'POST' });
    } finally {
      await carregar();
    }
  }
});

// --- Bilheteria (auth): sem conta, sem quadro. Cada conta, seus sites. ---
const bilheteria = document.getElementById('bilheteria');
const painel = document.getElementById('painel');
const contaBox = document.getElementById('conta');
const formAuth = document.getElementById('form-auth');
const mensagemAuth = document.getElementById('mensagem-auth');
let modoAuth = 'entrar';
let logado = false;

function mostrarAuth(modo) {
  modoAuth = modo;
  document.getElementById('campo-nome').hidden = modo !== 'criar';
  document.getElementById('aba-entrar').classList.toggle('ativa', modo === 'entrar');
  document.getElementById('aba-criar').classList.toggle('ativa', modo === 'criar');
  document.getElementById('botao-auth').textContent = modo === 'criar' ? 'Criar conta e entrar' : 'Entrar';
  formAuth.senha.autocomplete = modo === 'criar' ? 'new-password' : 'current-password';
}
document.getElementById('aba-entrar').addEventListener('click', () => mostrarAuth('entrar'));
document.getElementById('aba-criar').addEventListener('click', () => mostrarAuth('criar'));

let jaChecouAoEntrar = false;
function entrarNaEstacao(usuario) {
  logado = true;
  bilheteria.hidden = true;
  painel.hidden = false;
  contaBox.classList.add('visivel');
  document.getElementById('quem').textContent = `Passageiro: ${usuario.nome} (${usuario.email}) — só os teus sites no quadro.`;
  carregar().then(() => {
    // Demo online sem processo 24h: ao abrir, checa quem já venceu.
    // A rodada contínua é do relógio externo (banner no topo).
    if (!jaChecouAoEntrar) { jaChecouAoEntrar = true; checarVencidos(); }
  });
}

async function checarVencidos() {
  const agora = Date.now();
  const vencidos = sitesCache.filter((s) => s.ativo && (
    !s.ultimaChecagem ||
    agora - new Date(s.ultimaChecagem.em).getTime() >= s.intervaloSeg * 1000));
  for (const s of vencidos) {
    await fetch(`/api/sites/${s.id}/checar`, { method: 'POST' }).catch(() => {});
  }
  if (vencidos.length) await carregar();
}

document.getElementById('botao-checar-todos').addEventListener('click', async (evento) => {
  const botao = evento.currentTarget;
  botao.disabled = true; botao.textContent = 'Checando…';
  try {
    for (const s of sitesCache.filter((x) => x.ativo)) {
      await fetch(`/api/sites/${s.id}/checar`, { method: 'POST' }).catch(() => {});
    }
    await carregar();
  } finally {
    botao.disabled = false; botao.textContent = 'Checar todos agora';
  }
});

// Banner honesto do relógio: lê /api/status e diz quando foi a última
// rodada automática e quem chamou — sem fingir vigia 24h.
async function atualizarStatusDemo() {
  const el = document.getElementById('demo-status');
  try {
    const resp = await fetch('/api/status');
    const st = await resp.json();
    if (!st.ultimaRodadaCron) {
      el.textContent = '⏰ Relógio externo ainda não pingou nenhuma vez — por enquanto só checagem manual/ao abrir. (Passo pendente: criar o job gratuito no cron-job.org.)';
      return;
    }
    const seg = Math.max(0, Math.round((Date.now() - new Date(st.ultimaRodadaCron).getTime()) / 1000));
    const quando = seg < 90 ? `há ${seg}s` : `há ${Math.round(seg / 60)} min`;
    const fonte = st.fonteUltimaCron === 'cron-job.org' ? 'cron-job.org (minuto em minuto)'
      : st.fonteUltimaCron === 'vercel-schedules' ? 'reserva Vercel Schedules (~15 min)'
      : 'chamada manual/outra';
    el.textContent = seg <= 180
      ? `⏰ Relógio ativo: última rodada automática ${quando}, via ${fonte} · ${st.totalRodadasCron} rodada(s) no total · banco: ${st.persistencia}.`
      : `⏰ Última rodada automática ${quando}, via ${fonte} — se o cron-job.org já foi configurado, era pra ser de minuto em minuto; confere lá. Banco: ${st.persistencia}.`;
  } catch {
    el.textContent = '⏰ Não consegui ler /api/status agora.';
  }
}
atualizarStatusDemo();
setInterval(atualizarStatusDemo, 30000);

function sairDaEstacao() {
  logado = false;
  painel.hidden = true;
  contaBox.classList.remove('visivel');
  bilheteria.hidden = false;
  linhas.innerHTML = '';
}

formAuth.addEventListener('submit', async (evento) => {
  evento.preventDefault();
  const dados = new FormData(formAuth);
  const corpo = { email: dados.get('email'), senha: dados.get('senha') };
  if (modoAuth === 'criar') corpo.nome = dados.get('nome');
  try {
    const resp = await fetch(modoAuth === 'criar' ? '/api/auth/registrar' : '/api/auth/login', {
      method: 'POST', headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(corpo),
    });
    const resultado = await resp.json().catch(() => ({}));
    if (!resp.ok) throw new Error(resultado.erro || 'HTTP ' + resp.status);
    mensagemAuth.textContent = '';
    formAuth.reset();
    entrarNaEstacao(resultado.usuario);
  } catch (e) {
    mensagemAuth.textContent = 'Não deu: ' + e.message;
    mensagemAuth.className = 'erro-msg';
  }
});

document.getElementById('botao-sair').addEventListener('click', async () => {
  await fetch('/api/auth/logout', { method: 'POST' }).catch(() => {});
  sairDaEstacao();
});

async function verificarSessao() {
  try {
    const resp = await fetch('/api/auth/eu');
    if (!resp.ok) throw new Error('sem sessão');
    const dados = await resp.json();
    entrarNaEstacao(dados.usuario);
  } catch {
    sairDaEstacao();
  }
}

verificarSessao();
setInterval(() => { if (logado) carregar(); }, 5000);
