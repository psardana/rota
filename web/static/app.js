'use strict';

// ---------- small helpers ----------

// h builds elements with text nodes only, so names from agents can never inject markup.
function h(tag, attrs, ...kids) {
  const el = document.createElement(tag);
  for (const [k, v] of Object.entries(attrs || {})) {
    if (v == null || v === false) continue;
    if (k === 'class') el.className = v;
    else if (k === 'style') el.style.cssText = v;
    else if (k.startsWith('on')) el.addEventListener(k.slice(2), v);
    else el.setAttribute(k, v === true ? '' : v);
  }
  for (const kid of kids.flat()) {
    if (kid == null || kid === false) continue;
    el.append(kid instanceof Node ? kid : document.createTextNode(String(kid)));
  }
  return el;
}
const $ = (s) => document.querySelector(s);
const $$ = (s) => Array.from(document.querySelectorAll(s));

async function api(method, path, body) {
  const res = await fetch(path, {
    method,
    headers: { 'Content-Type': 'application/json', 'X-Rota': '1' },
    body: body === undefined ? undefined : JSON.stringify(body),
  });
  const data = await res.json().catch(() => ({}));
  if (!res.ok) throw new Error(data.error || res.statusText);
  return data;
}

const ZERO = '0001-01-01T00:00:00Z';
const isZero = (t) => !t || t === ZERO || t.startsWith('0001-');
const D = (t) => new Date(t);
const pad = (n) => String(n).padStart(2, '0');
const hm = (d) => pad(d.getHours()) + ':' + pad(d.getMinutes());
function when(t, now) {
  const d = D(t);
  const n = now || new Date();
  if (d.toDateString() === n.toDateString()) return hm(d);
  const tomorrow = new Date(n); tomorrow.setDate(n.getDate() + 1);
  if (d.toDateString() === tomorrow.toDateString()) return 'tomorrow ' + hm(d);
  return d.toLocaleDateString(undefined, { weekday: 'short', day: 'numeric', month: 'short' }) + ' ' + hm(d);
}
function ago(t) {
  const s = (Date.now() - D(t).getTime()) / 1000;
  if (s < 60) return 'just now';
  if (s < 3600) return Math.round(s / 60) + ' min ago';
  if (s < 86400) return hm(D(t));
  return when(t);
}
const swatch = (id) => `var(--b${((id - 1) % 8) + 1})`;
const localInput = (d) => `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}T${pad(d.getHours())}:${pad(d.getMinutes())}`;

// ---------- theme ----------

function applyTheme(pref) {
  localStorage.setItem('rota-theme', pref);
  const dark = pref === 'dark' || (pref === 'system' && matchMedia('(prefers-color-scheme: dark)').matches);
  document.documentElement.dataset.theme = dark ? 'dark' : 'light';
  document.documentElement.dataset.pref = pref;
  for (const b of $$('#theme button')) b.setAttribute('aria-checked', String(b.dataset.theme === pref));
}
$$('#theme button').forEach((b) => b.addEventListener('click', () => applyTheme(b.dataset.theme)));
matchMedia('(prefers-color-scheme: dark)').addEventListener('change', () => {
  if ((localStorage.getItem('rota-theme') || 'light') === 'system') applyTheme('system');
});
applyTheme(localStorage.getItem('rota-theme') || 'light');

// ---------- views ----------

function route() {
  const view = (location.hash || '#load').slice(1);
  const known = $$('[data-panel]').map((p) => p.dataset.panel);
  const v = known.includes(view) ? view : 'load';
  for (const p of $$('[data-panel]')) p.hidden = p.dataset.panel !== v;
  for (const a of $$('.tabs a')) {
    if (a.dataset.view === v) a.setAttribute('aria-current', 'page');
    else a.removeAttribute('aria-current');
  }
  if (v === 'activity' && state) markRead();
}
addEventListener('hashchange', route);

// ---------- state ----------

let state = null;
let settingsFilled = false;

async function refresh() {
  try {
    state = await api('GET', '/api/state');
  } catch (e) {
    $('#down').hidden = false;
    return;
  }
  $('#down').hidden = true;
  try {
    render();
  } catch (e) {
    console.error('Rota could not draw the page:', e);
  }
}

// What to call this computer: "Mac" on macOS, "computer" elsewhere.
function noun(s) { return (s && s.noun) || 'Mac'; }

let showFinished = localStorage.getItem('rota-show-finished') === '1';
$('#show-finished').checked = showFinished;
$('#show-finished').addEventListener('change', (e) => {
  showFinished = e.target.checked;
  localStorage.setItem('rota-show-finished', showFinished ? '1' : '0');
  if (state) render();
});

function render() {
  document.querySelectorAll('.noun').forEach((el) => { el.textContent = noun(state); });
  const s = state;
  const jobs = new Map(s.jobs.map((j) => [j.id, j]));
  renderAffected(s);
  renderChart(s, jobs);
  renderNow(s);
  renderLimits(s, jobs);
  renderResources(s);
  const active = s.jobs.filter((j) => ['waiting', 'running', 'paused'].includes(j.state));
  const busy = active.length > 0 || (s.plan.blocks || []).some((b) => D(b.end) > D(s.now) && D(b.start) < new Date(D(s.now).getTime() + 16 * 3600e3));
  $('#load-idle').hidden = busy;
  for (const el of $$('#load-card [data-busy]')) el.hidden = !busy;
  $('#jobs-active-card').hidden = active.length === 0;
  renderJobs($('#jobs-active'), s, active);
  const shown = showFinished ? s.jobs.slice().reverse() : active.slice().reverse();
  const keep = (s.settings && s.settings.keepDays) || 7;
  $('#jobs-all-sub').textContent = showFinished ? `Waiting, running, paused and finished in the last ${keep} ${keep === 1 ? 'day' : 'days'}` : 'Waiting, running and paused';
  $('#jobs-all-empty').textContent = showFinished ? `No jobs in the last ${keep} ${keep === 1 ? 'day' : 'days'}.` : 'No jobs waiting or running.';
  renderJobs($('#jobs-all'), s, shown);
  $('#jobs-all').hidden = shown.length === 0;
  $('#jobs-all-empty').hidden = shown.length > 0;
  renderWeek(s, jobs);
  renderBlocks(s);
  renderFeed(s);
  renderEnforce(s);
  if (!settingsFilled) fillSettings(s.settings);
  if (!enforceFilled) fillEnforce(s.settings);
  if ((location.hash || '#load') === '#activity' && s.unread) markRead();
}

function renderAffected(s) {
  const box = $('#affected');
  if (!s.affected || !s.affected.length) { box.hidden = true; return; }
  box.replaceChildren(
    'Your time cuts into running jobs. Rota tells them at their next check-in:',
    h('ul', {}, s.affected.map((a) => h('li', {}, a.name + ': ' + (a.verdict === 'pause' ? 'pause now' : 'wrap up by ' + when(a.until, D(s.now))) + ' (' + a.reason + ')')))
  );
  box.hidden = false;
}

// ---------- chart ----------

const SPAN_H = 16, COLS = 64, PLOT_H = 220;

function renderChart(s, jobs) {
  const now = D(s.now);
  const start = new Date(now); start.setMinutes(0, 0, 0); start.setHours(start.getHours() - 2);
  const span = SPAN_H * 3600e3;
  const pct = (t) => ((D(t).getTime() - start.getTime()) / span) * 100;
  const plot = $('#plot');
  const kids = [h('div', { class: 'cap' })];
  const cap = s.plan.capacity.cpu || 1;

  for (const b of s.plan.blocks || []) {
    const l = Math.max(0, pct(b.start)), r = Math.min(100, pct(b.end));
    if (r <= 0 || l >= 100) continue;
    kids.push(h('div', { class: 'block', style: `left:${l}%;width:${r - l}%` }, h('span', {}, (b.label || 'Your time') + ', ' + hm(D(b.start)) + '–' + hm(D(b.end)))));
  }

  const runs = s.plan.runs || [];
  for (let i = 0; i < COLS; i++) {
    const mid = start.getTime() + (i + 0.5) * span / COLS;
    let y = 0;
    const active = runs.filter((r) => D(r.start).getTime() <= mid && D(r.end).getTime() > mid)
      .sort((a, b) => a.jobId - b.jobId);
    for (const r of active) {
      const j = jobs.get(r.jobId);
      if (!j) continue;
      const hgt = Math.max(2, (j.cpu / cap) * PLOT_H);
      const cls = ['cell', mid > now.getTime() ? 'future' : '', r.atRisk ? 'risk' : ''].join(' ');
      kids.push(h('div', {
        class: cls, title: `${j.name}: ${j.cpu} cores`,
        style: `left:calc(${(i / COLS) * 100}% + 0.5px);width:calc(${100 / COLS}% - 1px);bottom:${y}px;height:${hgt - 1}px;background:${swatch(j.id)}`,
      }));
      y += hgt;
    }
  }
  const np = pct(now);
  kids.push(h('div', { class: 'now', style: `left:${np}%` }, h('span', {}, hm(now))));
  plot.replaceChildren(...kids);

  const labels = [];
  for (let k = 0; k <= SPAN_H; k += 2) labels.push(h('span', {}, hm(new Date(start.getTime() + k * 3600e3))));
  $('#hours').replaceChildren(...labels);

  const strip = (el, field, total) => {
    const segs = [];
    for (const r of runs) {
      const j = jobs.get(r.jobId);
      if (!j || !j[field]) continue;
      const l = Math.max(0, pct(r.start)), rr = Math.min(100, pct(r.end));
      if (rr <= 0 || l >= 100) continue;
      const op = Math.min(1, 0.35 + j[field] / total);
      segs.push(h('span', { title: `${j.name}`, style: `left:${l}%;width:${rr - l}%;background:${swatch(j.id)};opacity:${op}` }));
    }
    el.replaceChildren(...segs);
  };
  strip($('#strip-ram'), 'ramGB', s.plan.capacity.ramGB || 16);
  strip($('#strip-gpu'), 'gpu', 100);
}

function renderNow(s) {
  const m = s.machine;
  $('#now-cpu').textContent = m.cores ? Math.round((m.cpuUsed / m.cores) * 100) + '%' : '–';
  $('#now-ram').textContent = m.ramGB ? Math.round(m.ramUsedGB) + ' GB' : '–';
  $('#now-ram-of').textContent = m.ramGB ? 'of ' + Math.round(m.ramGB) + ' GB' : 'memory';
  $('#now-gpu').textContent = m.gpuPct < 3 ? 'Idle' : Math.round(m.gpuPct) + '%';
  $('#machine-name').textContent = m.model ? `${m.model}, ${m.cores} cores. Jobs may count on ${s.plan.capacity.cpu.toFixed(1)} cores and ${Math.round(s.plan.capacity.ramGB)} GB.` : '';
}

const TOOL_NAMES = { claude: 'Claude Code', codex: 'Codex', opencode: 'OpenCode', gemini: 'Gemini CLI', script: 'Script' };
const toolName = (t) => TOOL_NAMES[t] || t;

function renderLimits(s, jobs) {
  const list = s.plan.limits || [];
  $('#limits-card').hidden = list.length === 0;
  $('#limit-empty').hidden = list.length > 0;
  const rows = list.map((l) => {
    const risky = l.projected > 100 || (l.atRisk && l.atRisk.length);
    const now = Math.min(100, l.pct), proj = Math.min(100, l.projected) - now;
    return h('div', { class: 'limit' },
      h('span', {}, toolName(l.tool)),
      h('span', { class: risky ? 'warn-text' : 'muted', style: risky ? 'font-weight:600' : '' },
        Math.round(l.pct) + '%' + (l.projected > l.pct ? ' → ' + Math.round(l.projected) + '%' : '')),
      h('div', { class: 'bar', title: 'Solid: used. Light: planned jobs.' },
        h('span', { style: `width:${now}%;background:${risky ? 'var(--warn-bar)' : 'var(--muted)'}` }),
        h('span', { style: `width:${Math.max(0, proj)}%;background:${risky ? 'var(--warn-bar)' : 'var(--muted)'};opacity:.35` })));
  });
  $('#limits').replaceChildren(...rows);
  const notes = [];
  for (const l of list) {
    for (const id of l.atRisk || []) {
      const j = jobs.get(id);
      if (j) notes.push(`${j.name} may not finish before ${toolName(l.tool)}${isZero(l.resetsAt) ? '' : ' resets at ' + hm(D(l.resetsAt))}.`);
    }
  }
  $('#limit-note').hidden = notes.length === 0;
  $('#limit-note').textContent = notes.join(' ') + (notes.length ? ' This is a warning only; nothing is held back.' : '');
}

// Named resources: logins, ports and the like that jobs take turns on.
function renderResources(s) {
  const list = s.resources || [];
  $('#resources-card').hidden = list.length === 0;
  $('#resources').replaceChildren(...list.map((r) => {
    const bits = [];
    if (r.holders.length) bits.push('held by ' + r.holders.join(', '));
    if (r.waiting) bits.push(r.waiting + ' waiting');
    return h('div', { class: 'limit' },
      h('span', {}, r.name),
      h('span', { class: 'muted' }, r.holders.length + ' of ' + r.capacity),
      h('div', { class: 'muted small', style: 'grid-column:1/-1' }, bits.join(' · ') || 'free'));
  }));
}

// ---------- jobs ----------

function triggersText(j) {
  if (!j.triggers || !j.triggers.length) return 'One-off, as soon as possible';
  return j.triggers.map((t) => {
    switch (t.kind) {
      case 'at': return 'At ' + when(t.at);
      case 'cron': return 'Cron ' + t.cron;
      case 'window': return t.from + '–' + t.to + (t.days && t.days.length ? ' ' + t.days.map((d) => ['Sun', 'Mon', 'Tue', 'Wed', 'Thu', 'Fri', 'Sat'][d]).join(',') : '');
      case 'idle': return 'When idle ' + t.idleMin + ' min';
      default: return t.kind;
    }
  }).join(', ');
}

function needsText(j) {
  const cores = +j.cpu.toFixed(1);
  const parts = [`${cores} ${cores === 1 ? 'core' : 'cores'}`, `${+j.ramGB.toFixed(1)} GB`];
  if (j.gpu) parts.push(`GPU ${Math.round(j.gpu)}%`);
  if (j.estMin) parts.push(j.estMin >= 60 ? `${+(j.estMin / 60).toFixed(1)} h` : `${j.estMin} min`);
  if (j.needs && j.needs.length) parts.push(j.needs.join(', '));
  return parts.join(', ');
}

function answer(j, d, now) {
  const e = j.enforce;
  if (e && j.kind === 'session') {
    const sub = [];
    if (j.state === 'running') sub.push('Never frozen');
    const kids = (state.jobs || []).filter((c) => c.enforce && c.enforce.parentJob === j.id);
    const seen = kids.filter((c) => c.kind === 'noticed').length;
    const routed = kids.length - seen;
    if (routed) sub.push(routed + (routed === 1 ? ' heavy command' : ' heavy commands') + ' sent through Rota');
    if (seen) sub.push(seen + (seen === 1 ? ' heavy command' : ' heavy commands') + ' noticed');
    if (e.stopped) sub.push('backstop stopped ' + e.stopped + (e.stopped === 1 ? ' process' : ' processes'));
    if (j.state === 'paused' && e.resumePending) {
      const until = d && !isZero(d.until) ? ' after ' + when(d.until, now) : ' when there is room';
      return ['Wrapped up for your time', ['resumes' + until].concat(sub).join(' · ')];
    }
    if (j.state === 'running' && d && (d.verdict === 'wrapup' || d.verdict === 'pause')) {
      const head = d.verdict === 'pause' ? 'Asked to stop now' : 'Asked to wrap up by ' + when(d.until, now);
      return [head, sub.join(' · ') || d.reason, true];
    }
    if (j.state === 'running') return ['Working', ['since ' + hm(D(j.startedAt))].concat(sub).join(' · ')];
  }
  if (e && e.backend && j.kind !== 'session') {
    if (j.state === 'paused' && e.frozen) {
      return ['Paused by Rota at ' + hm(D(j.pausedAt)), 'Holds ' + (+j.ramGB.toFixed(1)) + ' GB while paused · resumes when there is room'];
    }
    if (j.state === 'running') {
      const mins = Math.max(0, Math.round((D(now) - D(j.startedAt)) / 60000));
      if (e.escapes) return ['Running for ' + mins + ' min', e.escapes + ': pause and stop would miss it', true];
      if (d && d.verdict === 'pause') return ['Running for ' + mins + ' min', 'Rota pauses it now: ' + d.reason, true];
      if (d && d.verdict === 'wrapup') return ['Running for ' + mins + ' min', 'Rota pauses it at ' + when(d.until, now) + ': ' + d.reason, true];
      const end = new Date(D(j.startedAt).getTime() + (j.estMin || 30) * 60000);
      return ['Running for ' + mins + ' min', 'Expected done ' + when(end.toISOString(), now)];
    }
    if (j.state === 'waiting' && d && d.verdict === 'go') return ['Starting', 'held in ' + e.backend + ' until Rota starts it'];
    if (j.state === 'done' || j.state === 'failed') {
      const ex = e.exit != null ? 'exit ' + e.exit : '';
      return [j.state === 'done' ? 'Finished' : 'Failed', [ex, isZero(j.finishedAt) ? '' : ago(j.finishedAt)].filter(Boolean).join(' · '), j.state === 'failed'];
    }
  }
  switch (j.state) {
    case 'running':
      if (!d) return ['Running', ''];
      if (d.verdict === 'pause') return ['Asked to pause', d.reason, true];
      if (d.verdict === 'wrapup') return ['Wrap up by ' + when(d.until, now), d.reason, true];
      return ['Running', 'since ' + hm(D(j.startedAt)) + (isZero(j.lastCheckin) ? '' : ', checked in ' + ago(j.lastCheckin))];
    case 'waiting':
    case 'paused':
      if (!d) return ['Waiting', ''];
      if (d.verdict === 'go') return ['Go now', 'waiting for the agent to ask'];
      return [isZero(d.until) ? 'Waiting' : 'Starts ' + when(d.until, now), d.reason];
    case 'done': return ['Finished', isZero(j.finishedAt) ? '' : ago(j.finishedAt)];
    case 'failed': return ['Failed', isZero(j.finishedAt) ? '' : ago(j.finishedAt), true];
    case 'lost': return ['Stopped checking in', 'its share was released', true];
    case 'cancelled': return ['Cancelled', ''];
  }
  return [j.state, ''];
}

function renderJobs(el, s, list) {
  const now = D(s.now);
  const head = h('div', { class: 'job head', 'aria-hidden': 'true' },
    h('span'), h('span', {}, 'Job'), h('span', {}, 'When'), h('span', {}, 'Needs'), h('span', {}, 'Priority'), h('span', {}, 'Answer'), h('span'));
  const rows = list.map((j) => {
    const d = s.plan.decisions[j.id];
    const [main, sub, warn] = answer(j, d, now);
    const active = ['waiting', 'running', 'paused'].includes(j.state);
    const prio = h('select', {
      'aria-label': 'Priority of ' + j.name, disabled: !active,
      onchange: async (e) => { try { await api('PATCH', '/api/jobs/' + j.id, { priority: e.target.value }); refresh(); } catch (err) { alert(err.message); } },
    }, ['low', 'normal', 'high', 'urgent'].map((p) => h('option', { value: p, selected: (['low', 'normal', 'high', 'urgent'][j.priority] === p) }, p[0].toUpperCase() + p.slice(1))));
    return h('div', { class: 'job' },
      h('span', { class: 'sw', style: `background:${swatch(j.id)}` }),
      h('span', { class: 'name' },
        h('div', { title: j.name }, j.name),
        h('div', { class: 'sub', title: j.detail || j.dir },
          parentOf(j) ? 'from ' + parentOf(j).name : (j.project ? j.project + ', ' : '') + toolName(j.tool),
          enforceTags(j),
          j.enforce && !j.planned ? null : (j.planned ? h('span', { class: 'tag' }, 'Booked') : h('span', { class: 'tag adhoc' }, 'Unplanned')))),
      h('span', { class: 'muted' }, triggersText(j)),
      h('span', { class: 'muted' }, needsText(j)),
      prio,
      h('span', {},
        h('div', { class: 'answer' + (warn ? ' warn' : ''), style: 'font-weight:500' }, main),
        sub ? h('div', { class: 'sub' }, sub) : null,
        d && d.atRisk ? h('div', { class: 'risk' }, d.atRisk) : null),
      jobActions(j, active));
  });
  el.replaceChildren(head, ...rows);
}

// ---------- enforcer mode ----------

function parentOf(j) {
  const p = j.enforce && j.enforce.parentJob;
  return p ? (state.jobs || []).find((x) => x.id === p) : null;
}

function enforceTags(j) {
  const e = j.enforce;
  if (!e) return null;
  if (j.kind === 'session') return h('span', { class: 'tag session' }, 'Live session · hooks');
  if (j.kind === 'noticed') return h('span', { class: 'tag session', title: 'Rota saw this command use a lot for 30 seconds. It only watches it.' }, 'Noticed');
  const tags = [];
  if (e.backend) tags.push(h('span', { class: 'tag enf' }, 'Enforced' + (e.taskId >= 0 ? ' · ' + e.backend + ' task ' + e.taskId : '')));
  if (e.escapes) tags.push(h('span', { class: 'tag escape', title: e.escapes }, 'Not fully enforceable'));
  return tags;
}

async function cancelJob(j) {
  const enforced = j.enforce && j.enforce.backend && j.kind !== 'session';
  const ask = enforced
    ? 'Stop "' + j.name + '"? Rota ends the command now and keeps its log.'
    : 'Take "' + j.name + '" off the list? The agent will be told it was cancelled when it next asks.';
  if (!confirm(ask)) return false;
  try { await api('POST', `/api/jobs/${j.id}/cancel`); } catch (err) { alert(err.message); return false; }
  refresh();
  return true;
}

function jobActions(j, active) {
  const acts = [];
  if (j.enforce && j.kind === 'session') {
    if ((state.jobs || []).some((c) => c.enforce && c.enforce.parentJob === j.id)) {
      acts.push(h('button', { class: 'btn small', type: 'button', 'aria-label': 'Commands of ' + j.name, onclick: () => openCommands(j) }, 'Commands'));
    }
  } else if (j.enforce && j.enforce.backend) {
    acts.push(h('button', { class: 'btn small', type: 'button', 'aria-label': 'Log of ' + j.name, onclick: () => openLog(j.id) }, 'Log'));
    if (active) acts.push(h('button', { class: 'btn small', type: 'button', 'aria-label': 'Stop ' + j.name, onclick: () => cancelJob(j) }, 'Stop'));
  } else if (active && j.kind !== 'noticed') {
    acts.push(h('button', { class: 'btn small', type: 'button', 'aria-label': 'Cancel ' + j.name, onclick: () => cancelJob(j) }, 'Cancel'));
  }
  return h('span', { class: 'acts' }, acts);
}

function renderEnforce(s) {
  const st = s.enforce || {};
  const chip = $('#enforce-chip');
  const used = (s.jobs || []).some((j) => j.enforce);
  chip.hidden = !(st.ok || used);
  chip.classList.toggle('off', !st.ok);
  $('#enforce-chip-text').textContent = st.ok ? 'Enforcer ready' : 'Enforcer unavailable';
  chip.title = st.ok
    ? `${st.backend} ready, group ${st.group} (${st.parallel === 0 ? 'no limit' : st.parallel + ' at a time'})`
    : (st.error || '');
  const stateEl = $('#enforce-state');
  stateEl.replaceChildren(h('span', { class: 'state-dot' + (st.ok ? '' : ' off') }), ' ',
    st.ok ? `${st.backend}${st.version ? ' ' + st.version : ''} answering` : 'pueue not answering');
  stateEl.title = st.ok ? '' : (st.error || '');
  const hooks = st.hooks || {};
  $('#hooks-list').replaceChildren(
    h('div', { class: 'row' },
      h('span', { class: 'tag ' + (hooks.claude ? 'session' : '') }, 'Claude Code · ' + (hooks.claude ? 'installed' : 'not installed')),
      h('span', { class: 'muted small' }, st.sessions ? st.sessions + (st.sessions === 1 ? ' live session reporting' : ' live sessions reporting') : 'no live sessions')),
    h('div', { class: 'row' }, h('span', { class: 'tag' }, 'Codex, OpenCode, Gemini CLI · not yet')));
}

// The log dialog.
const logDlg = $('#log-dialog');
let logJob = 0, logRun = 0, logTimer = null, logPath = '';
async function loadLog() {
  if (!logJob) return;
  let res;
  try { res = await api('GET', `/api/jobs/${logJob}/log` + (logRun ? '?run=' + logRun : '')); } catch (err) {
    $('#log-text').textContent = err.message;
    return;
  }
  const j = res.job, e = j.enforce || {};
  const now = state ? D(state.now) : new Date();
  $('#log-title').textContent = j.name;
  $('#log-sub').textContent = [`Job ${j.id}`, e.taskId >= 0 ? `${e.backend || 'pueue'} task ${e.taskId}` : '', j.runs ? `run ${j.runs}` : '',
    isZero(j.startedAt) ? '' : 'started ' + when(j.startedAt, now), j.dir ? 'in ' + j.dir : ''].filter(Boolean).join(' · ');
  const live = (res.runs || []).some((r) => r.live && (!logRun || r.run === logRun));
  const stateTag = j.state === 'running' ? h('span', { class: 'tag enf' }, 'Running · live')
    : j.state === 'paused' ? h('span', { class: 'tag escape' }, 'Paused by Rota')
    : h('span', { class: 'tag' }, j.state[0].toUpperCase() + j.state.slice(1) + (e.exit != null ? ' · exit ' + e.exit : ''));
  $('#log-tags').replaceChildren(stateTag, h('span', { class: 'tag' }, e.command || j.detail || ''),
    e.escapes ? h('span', { class: 'tag escape' }, 'Not fully enforceable: ' + e.escapes) : '');
  const runs = res.runs || [];
  $('#log-runs').hidden = runs.length < 2;
  const current = logRun || (runs[0] && runs[0].run);
  $('#log-runs').replaceChildren(...runs.map((r, i) => h('button', {
    type: 'button', role: 'tab', 'aria-selected': String(r.run === current), 'aria-checked': String(r.run === current),
    onclick: () => { logRun = r.run; loadLog(); },
  }, i === 0 ? 'This run' : 'Run ' + r.run)));
  const pre = $('#log-text');
  const atEnd = pre.scrollTop + pre.clientHeight >= pre.scrollHeight - 8;
  pre.textContent = res.log || (j.state === 'waiting' ? 'Not started yet. Rota starts it when there is room.' : 'No output.');
  if ($('#log-follow').checked && atEnd) pre.scrollTop = pre.scrollHeight;
  logPath = live ? '' : (e.log || '');
  $('#log-path').textContent = logPath ? 'Kept in ' + logPath.replace(/^.*\/Rota\//, 'Rota/') : (live ? 'Kept in Rota/logs once it ends' : '');
  $('#log-copy').hidden = !logPath;
  $('#log-stop').hidden = !['waiting', 'running', 'paused'].includes(j.state);
  $('#log-stop').onclick = async () => { if (await cancelJob(j)) loadLog(); };
  clearTimeout(logTimer);
  if (logDlg.open && live && $('#log-follow').checked) logTimer = setTimeout(loadLog, 2000);
}
function openLog(id) {
  logJob = id; logRun = 0;
  $('#log-text').textContent = '';
  if (!logDlg.open) logDlg.showModal();
  loadLog();
}
$('#log-close').addEventListener('click', () => logDlg.close());
logDlg.addEventListener('close', () => { clearTimeout(logTimer); logJob = 0; });
$('#log-follow').addEventListener('change', loadLog);
$('#log-copy').addEventListener('click', async () => {
  try { await navigator.clipboard.writeText(logPath); $('#log-copy').textContent = 'Copied'; setTimeout(() => { $('#log-copy').textContent = 'Copy path'; }, 1500); } catch (e) { /* clipboard refused */ }
});

// The commands a session sent through Rota, and those Rota noticed.
const cmdsDlg = $('#cmds-dialog');
function openCommands(session) {
  const kids = (state.jobs || []).filter((c) => c.enforce && c.enforce.parentJob === session.id).reverse();
  $('#cmds-title').textContent = session.name;
  $('#cmds-list').replaceChildren(...kids.map((c) => h('div', { class: 'cmd' },
    h('span', {}, h('div', {}, c.enforce.command || c.name), h('div', { class: 'muted small' }, answer(c, state.plan.decisions[c.id], D(state.now))[0])),
    h('span', { class: 'muted small' }, isZero(c.createdAt) ? '' : when(c.createdAt, D(state.now))),
    c.kind === 'noticed' ? null : h('button', { class: 'btn small', type: 'button', onclick: () => { cmdsDlg.close(); openLog(c.id); } }, 'Log'))));
  cmdsDlg.showModal();
}
$('#cmds-close').addEventListener('click', () => cmdsDlg.close());

// ---------- week ----------

function projectColor(names) {
  const sorted = names.slice().sort();
  return (name) => `var(--b${(sorted.indexOf(name) % 8) + 1})`;
}

let weekOffset = new URLSearchParams(location.search).get('week') === '1' ? 1 : 0;
let weekLayout = localStorage.getItem('rota-week-layout') || 'calendar';
function syncWeekControls() {
  for (const b of $$('#week-pick button')) b.setAttribute('aria-checked', String(+b.dataset.week === weekOffset));
  for (const b of $$('#week-layout button')) b.setAttribute('aria-checked', String(b.dataset.layout === weekLayout));
  $('#week-pick').hidden = weekLayout !== 'calendar';
  $('#cal').hidden = weekLayout !== 'calendar';
  $('#week').hidden = weekLayout !== 'lanes';
}
$$('#week-pick button').forEach((b) => b.addEventListener('click', () => { weekOffset = +b.dataset.week; syncWeekControls(); if (state) render(); }));
$$('#week-layout button').forEach((b) => b.addEventListener('click', () => { weekLayout = b.dataset.layout; localStorage.setItem('rota-week-layout', weekLayout); syncWeekControls(); if (state) render(); }));
syncWeekControls();

// The calendar starts today, so it never opens on days that are over.
function weekStart(now, offset) {
  const d = new Date(now); d.setHours(0, 0, 0, 0);
  d.setDate(d.getDate() + 7 * offset);
  return d;
}

const HOUR_PX = 22;

function shortName(j) {
  const p = (j.project || '') + ':';
  return j.project && j.name.toLowerCase().startsWith(p.toLowerCase()) ? j.name.slice(p.length).trim() : j.name;
}

// The week shows what someone booked or announced. Live sessions and the
// commands their hooks queued are on the Load and Jobs tabs.
const inWeek = (j) => Boolean(j) && j.kind !== 'session' && !(j.enforce && j.enforce.parentJob);

function renderCalendar(s, jobs, color) {
  const now = D(s.now);
  const start = weekStart(now, weekOffset);
  const end = new Date(start); end.setDate(end.getDate() + 7);
  const last = new Date(end.getTime() - 1);
  $('#week-title').textContent = weekOffset === 0 ? 'Next 7 days' : 'The 7 days after';
  $('#week-sub').textContent = start.toLocaleDateString(undefined, { day: 'numeric', month: 'long' }) + ' to ' +
    last.toLocaleDateString(undefined, { day: 'numeric', month: 'long' }) + '. Unplanned jobs have a dashed outline; your time is hatched.';
  const H = 24 * HOUR_PX;
  const kids = [h('div', { class: 'dhead' })];
  const cols = [];
  for (let d = 0; d < 7; d++) {
    const day = new Date(start); day.setDate(start.getDate() + d);
    const isToday = day.toDateString() === now.toDateString();
    kids.push(h('div', { class: 'dhead' + (isToday ? ' today' : '') },
      h('span', { class: 'dow' }, day.toLocaleDateString(undefined, { weekday: 'short' })),
      h('span', { class: 'num' }, day.getDate())));
    const dayEnd = new Date(day); dayEnd.setDate(day.getDate() + 1);
    const col = h('div', { class: 'col' + (dayEnd <= now ? ' past' : ''), style: `height:${H}px` });
    for (let hr = 3; hr < 24; hr += 3) col.append(h('div', { class: 'grid-line', style: `top:${hr * HOUR_PX}px` }));
    cols.push({ day, dayEnd, col });
  }
  const hours = h('div', { class: 'hours', style: `height:${H}px` });
  for (let hr = 3; hr < 24; hr += 3) hours.append(h('span', { style: `top:${hr * HOUR_PX}px` }, pad(hr) + ':00'));

  // Draw the part of an interval that falls on each day.
  const place = (a, b, make) => {
    for (const c of cols) {
      const s0 = Math.max(a.getTime(), c.day.getTime()), e0 = Math.min(b.getTime(), c.dayEnd.getTime());
      if (e0 <= s0) continue;
      const top = ((s0 - c.day.getTime()) / 3600e3) * HOUR_PX;
      const hgt = Math.max(14, ((e0 - s0) / 3600e3) * HOUR_PX - 2);
      c.col.append(make(top, hgt));
    }
  };
  for (const b of s.plan.blocks || []) {
    place(D(b.start), D(b.end), (top, hgt) => h('div', {
      class: 'ev mine', style: `top:${top}px;height:${hgt}px;left:2px;right:2px`,
      title: (b.label || 'Your time') + ', ' + when(b.start, now) + ' to ' + hm(D(b.end)),
    }, h('span', { class: 't' }, b.label || 'Your time'), hgt > 26 ? h('span', { class: 's' }, hm(D(b.start)) + '–' + hm(D(b.end))) : null));
  }
  // Planned runs, plus runs that already finished this week.
  const items = [];
  for (const r of s.plan.runs || []) {
    const j = jobs.get(r.jobId);
    if (inWeek(j) && D(r.end) > start && D(r.start) < end) items.push({ j, a: D(r.start), b: D(r.end), risk: r.atRisk, done: false });
  }
  for (const j of s.jobs) {
    if (!inWeek(j) || isZero(j.startedAt) || isZero(j.finishedAt) || j.state === 'running') continue;
    const a0 = D(j.startedAt), b0 = D(j.finishedAt);
    if (b0 > a0 && b0 > start && a0 < end) items.push({ j, a: a0, b: b0, risk: false, done: true });
  }
  // Within each day, runs that overlap sit side by side (at most three across).
  for (const c of cols) {
    const pieces = items.map((it) => ({ it, a: Math.max(it.a.getTime(), c.day.getTime()), b: Math.min(it.b.getTime(), c.dayEnd.getTime()) }))
      .filter((p) => p.b > p.a).sort((x, y) => x.a - y.a);
    const ends = [];
    for (const p of pieces) {
      let lane = ends.findIndex((e) => e <= p.a);
      if (lane < 0) { lane = ends.length; ends.push(0); }
      ends[lane] = p.b;
      p.lane = lane;
    }
    const lanes = Math.max(1, Math.min(3, ends.length));
    const w = 100 / lanes;
    for (const p of pieces) {
      const { j } = p.it;
      const lane = Math.min(p.lane, lanes - 1);
      const top = ((p.a - c.day.getTime()) / 3600e3) * HOUR_PX;
      const hgt = Math.max(18, ((p.b - p.a) / 3600e3) * HOUR_PX - 2);
      c.col.append(h('div', {
        class: ['ev', j.planned ? '' : 'adhoc', p.it.risk ? 'risk' : '', p.it.done ? 'done' : ''].join(' '),
        style: `top:${top}px;height:${hgt}px;left:calc(${lane * w}% + 2px);width:calc(${w}% - 4px);background:${color(j.project || '')}`,
        title: `${j.name}${j.planned ? '' : ' (unplanned)'}${p.it.done ? ' (finished)' : ''}, ${when(p.it.a, now)} to ${hm(p.it.b)}`,
      }, h('span', { class: 't' }, shortName(j)), hgt > 30 ? h('span', { class: 's' }, (j.project ? j.project + ', ' : '') + hm(p.it.a)) : null));
    }
  }
  for (const c of cols) {
    if (now >= c.day && now < c.dayEnd) c.col.append(h('div', { class: 'nowline', style: `top:${((now - c.day) / 3600e3) * HOUR_PX}px` }));
  }
  kids.push(hours, ...cols.map((c) => c.col));
  $('#cal').replaceChildren(...kids);
}

function renderWeek(s, jobs) {
  const now = D(s.now);
  const start = new Date(now); start.setHours(0, 0, 0, 0);
  const span = 7 * 86400e3;
  const pct = (t) => ((D(t).getTime() - start.getTime()) / span) * 100;
  const projects = s.projects || [];
  const color = projectColor(projects.map((p) => p.name));
  if (weekLayout === 'calendar') renderCalendar(s, jobs, color);
  else {
    $('#week-title').textContent = 'Next 7 days';
    $('#week-sub').textContent = 'What each project booked. Unplanned jobs have a dashed outline.';
  }
  const warnings = projects.filter((p) => p.warning).length;
  $('#week-badge').hidden = !warnings;
  $('#week-badge').textContent = warnings;
  const weekBusy = projects.length > 0 || (s.plan.runs || []).some((r) => inWeek(jobs.get(r.jobId))) || (s.plan.blocks || []).length > 0;
  $('#week-idle').hidden = weekBusy;
  for (const el of $$('[data-week-busy]')) el.hidden = !weekBusy;
  $('#projects-side').hidden = projects.length === 0;
  if (!weekBusy) { $('#week').hidden = true; return; }
  syncWeekControls();
  const box = $('#week');
  if (!projects.length) { box.replaceChildren(); $('#projects').replaceChildren(); return; }

  const dayLabels = [];
  for (let d = 0; d < 7; d++) {
    const day = new Date(start.getTime() + d * 86400e3);
    dayLabels.push(h('span', { style: `left:${(d / 7) * 100}%` }, d === 0 ? 'Today' : day.toLocaleDateString(undefined, { weekday: 'short', day: 'numeric' })));
  }
  const names = [h('div'), ...projects.map((p) => h('div', { class: 'lane-name' },
    h('div', { title: p.name }, p.name),
    h('div', { class: 'sub' + (p.warning ? ' warn' : '') }, p.warning ? 'Nothing booked' : `${p.booked} booked, ${+p.hours.toFixed(1)} h`)))];

  const lanes = projects.map((p) => {
    const kids = [];
    for (const r of s.plan.runs || []) {
      const j = jobs.get(r.jobId);
      if (!inWeek(j) || j.project !== p.name) continue;
      const l = Math.max(0, pct(r.start)), rr = Math.min(100, pct(r.end));
      if (rr <= 0 || l >= 100) continue;
      kids.push(h('div', {
        class: ['run', j.planned ? '' : 'adhoc', r.atRisk ? 'risk' : ''].join(' '),
        title: `${j.name}${j.planned ? '' : ' (unplanned)'}: ${when(r.start, now)}–${hm(D(r.end))}`,
        style: `left:${l}%;width:${rr - l}%;background:${color(p.name)}`,
      }));
    }
    return h('div', { class: 'lane' }, kids);
  });
  const overlay = [];
  for (let d = 1; d < 7; d++) overlay.push(h('div', { class: 'dayline', style: `left:${(d / 7) * 100}%` }));
  for (const b of s.plan.blocks || []) {
    const l = Math.max(0, pct(b.start)), r = Math.min(100, pct(b.end));
    if (r <= 0 || l >= 100) continue;
    overlay.push(h('div', { class: 'block', title: (b.label || 'Your time') + ', ' + when(b.start, now) + '–' + hm(D(b.end)), style: `left:${l}%;width:${r - l}%` }));
  }
  overlay.push(h('div', { class: 'now', style: `left:${pct(now)}%` }));
  box.replaceChildren(
    ...names.slice(0, 1), h('div', { class: 'days' }, dayLabels),
    h('div', {}, names.slice(1)), h('div', { class: 'lanes' }, overlay, lanes));

  $('#projects').replaceChildren(...projects.map((p) => {
    const usage = Object.entries(p.usage || {}).filter(([, v]) => v > 0).map(([t, v]) => `${toolName(t)} ~${Math.round(v)}%`).join(', ');
    const bits = [];
    if (!p.warning) bits.push(`${p.booked} ${p.booked === 1 ? "run" : "runs"}, ${+p.hours.toFixed(1)} h, ${+p.coreHours.toFixed(0)} core-hours`);
    if (usage) bits.push(usage);
    if (p.unplanned) bits.push(`${p.unplanned} unplanned now`);
    return h('div', { class: 'project' },
      h('span', { class: 'sw', style: `background:${color(p.name)}` }),
      h('span', {}, p.name),
      h('span', { class: 'muted small' }, p.warning ? '' : 'through ' + when(p.through, now)),
      bits.length ? h('div', { class: 'sub' }, bits.join('; ')) : null,
      p.warning ? h('div', { class: 'sub warn' }, p.warning + ' Book it with rota book --project ' + p.name + ' …') : null);
  }));
}

// ---------- my time ----------

function renderBlocks(s) {
  const box = $('#blocks');
  if (!s.blocks.length) {
    box.replaceChildren(h('p', { class: 'muted small' }, 'None. Jobs may use the ' + noun(s) + ' around the clock.'));
    return;
  }
  box.replaceChildren(...s.blocks.map((b) => h('div', { class: 'block-row' },
    h('div', {},
      h('div', {}, when(b.start, D(s.now)) + ' – ' + when(b.end, D(b.start)) + (b.weekly ? ', every week' : '')),
      b.label ? h('div', { class: 'muted small' }, b.label) : null),
    h('button', {
      class: 'btn small', type: 'button', 'aria-label': 'Remove this block',
      onclick: async () => { await api('DELETE', '/api/blocks/' + b.id); refresh(); },
    }, 'Remove'))));
}

const blockForm = $('#block-form');
function setRange(from, to) {
  blockForm.from.value = localInput(from);
  blockForm.to.value = localInput(to);
}
(function initBlockForm() {
  const n = new Date(); n.setSeconds(0, 0);
  setRange(n, new Date(n.getTime() + 3600e3));
})();
$$('[data-quick]').forEach((b) => b.addEventListener('click', () => {
  const n = new Date(); n.setSeconds(0, 0);
  if (b.dataset.quick === 'tonight') {
    const t = new Date(n); t.setDate(t.getDate() + 1); t.setHours(8, 0, 0, 0);
    setRange(n, t);
  } else {
    setRange(n, new Date(n.getTime() + parseInt(b.dataset.quick, 10) * 3600e3));
  }
}));
blockForm.addEventListener('submit', async (e) => {
  e.preventDefault();
  const out = $('#block-result');
  out.className = 'result';
  try {
    const res = await api('POST', '/api/blocks', {
      start: new Date(blockForm.from.value).toISOString(),
      end: new Date(blockForm.to.value).toISOString(),
      label: blockForm.label.value,
      weekly: blockForm.weekly.checked,
    });
    const changes = res.changes || [];
    out.replaceChildren(changes.length ? 'Blocked. Rota adjusted these jobs:' : 'Blocked. No jobs had to move.',
      changes.length ? h('ul', {}, changes.map((c) => h('li', {}, c))) : '');
    blockForm.label.value = '';
    refresh();
  } catch (err) {
    out.className = 'result error';
    out.textContent = err.message;
  }
});

// ---------- activity ----------

function renderFeed(s) {
  const badge = $('#unread');
  badge.hidden = !s.unread;
  badge.textContent = s.unread;
  const list = s.events.map((e) => h('li', { class: [e.level === 'warn' ? 'warn' : '', e.read ? '' : 'unread'].join(' ') },
    h('time', { datetime: e.at }, ago(e.at)), feedIcon(e), h('span', { class: 'text' }, e.text)));
  $('#feed').replaceChildren(...(list.length ? list : [h('li', {}, h('span'), h('span'), h('span', { class: 'text muted' }, 'Nothing has happened yet.'))]));
}
// Small icons for the feed, drawn from text-coloured strokes.
const ICONS = {
  warn: 'M6 2.5v4.2M6 9.1v.3',
  pause: 'M4.2 3v6M7.8 3v6',
  play: 'M4.5 3l4 3-4 3z',
  check: 'M3 6.2l2 2L9 4',
};
function feedIcon(e) {
  let cls = '', path = '';
  if (e.level === 'warn') { cls = 'warn'; path = ICONS.warn; }
  else if (e.kind === 'enforce' && /^Paused/.test(e.text)) { cls = 'enf'; path = ICONS.pause; }
  else if (e.kind === 'enforce' && /^(Started|Resumed)/.test(e.text)) { cls = 'enf'; path = ICONS.play; }
  else if (e.kind === 'session') { cls = 'session'; path = ICONS.check; }
  const svg = document.createElementNS('http://www.w3.org/2000/svg', 'svg');
  svg.setAttribute('width', '12'); svg.setAttribute('height', '12'); svg.setAttribute('viewBox', '0 0 12 12'); svg.setAttribute('aria-hidden', 'true');
  if (path) {
    const p = document.createElementNS('http://www.w3.org/2000/svg', 'path');
    p.setAttribute('d', path); p.setAttribute('stroke', 'currentColor'); p.setAttribute('stroke-width', '1.8');
    p.setAttribute('fill', path === ICONS.play ? 'currentColor' : 'none'); p.setAttribute('stroke-linecap', 'round'); p.setAttribute('stroke-linejoin', 'round');
    svg.append(p);
  }
  return h('span', { class: 'ic ' + cls }, svg);
}

async function markRead() {
  if (!state || !state.events.length) return;
  const top = state.events[0].id;
  try { await api('POST', '/api/events/read', { upTo: top }); } catch (e) { /* next refresh retries */ }
  state.unread = 0;
  $('#unread').hidden = true;
}
$('#mark-read').addEventListener('click', async () => { await markRead(); refresh(); });

// ---------- settings ----------

const sForm = $('#settings-form');
function fillSettings(set) {
  sForm.cpuShare.value = Math.round(set.cpuShare * 100);
  sForm.ramReserveGB.value = set.ramReserveGB;
  sForm.gpuShare.value = Math.round(set.gpuShare * 100);
  sForm.checkinMin.value = set.checkinMin;
  sForm.lostAfterMin.value = set.lostAfterMin;
  sForm.wrapUpMin.value = set.wrapUpMin;
  sForm.preempt.checked = set.preempt;
  sForm.preemptWaitMin.value = set.preemptWaitMin;
  sForm.notify.checked = set.notify;
  sForm.keepDays.value = set.keepDays || 7;
  settingsFilled = true;
}
sForm.addEventListener('submit', async (e) => {
  e.preventDefault();
  const out = $('#settings-result');
  out.className = 'result';
  const set = Object.assign({}, state.settings, {
    cpuShare: +sForm.cpuShare.value / 100,
    ramReserveGB: +sForm.ramReserveGB.value,
    gpuShare: +sForm.gpuShare.value / 100,
    checkinMin: +sForm.checkinMin.value,
    lostAfterMin: +sForm.lostAfterMin.value,
    wrapUpMin: +sForm.wrapUpMin.value,
    preempt: sForm.preempt.checked,
    preemptWaitMin: +sForm.preemptWaitMin.value,
    notify: sForm.notify.checked,
    keepDays: +sForm.keepDays.value,
  });
  try {
    await api('PUT', '/api/settings', set);
    out.textContent = 'Saved.';
    refresh();
  } catch (err) {
    out.className = 'result error';
    out.textContent = err.message;
  }
});

// A field the browser refuses says why next to Save, and a stale "Saved."
// goes away as soon as anything changes.
for (const [form, out] of [['#settings-form', '#settings-result'], ['#enforce-form', '#enforce-result']]) {
  $(form).addEventListener('invalid', (e) => {
    const el = e.target;
    const name = (el.labels && el.labels[0] ? el.labels[0].textContent : el.getAttribute('aria-label') || el.name).trim();
    $(out).className = 'result error';
    $(out).textContent = `${name}: ${el.validationMessage}`;
  }, true);
  $(form).addEventListener('input', () => { $(out).className = 'result'; $(out).textContent = ''; });
}

const eForm = $('#enforce-form');
let enforceFilled = false;
function fillEnforce(set) {
  const e = set.enforce || {};
  eForm.group.value = e.group || 'heavy';
  eForm.parallel.value = e.parallel ?? 2;
  eForm.graceMin.value = e.graceMin ?? 5;
  eForm.stopCpu.value = e.stopCpu ?? 80;
  eForm.stopRamGB.value = e.stopRamGB ?? 2;
  eForm.resumeAuto.checked = !!e.resumeAuto;
  eForm.catch.checked = !e.catchOff;
  enforceFilled = true;
}
eForm.addEventListener('submit', async (ev) => {
  ev.preventDefault();
  const out = $('#enforce-result');
  out.className = 'result';
  const set = Object.assign({}, state.settings, {
    enforce: Object.assign({}, state.settings.enforce, {
      group: eForm.group.value.trim(), parallel: +eForm.parallel.value, graceMin: +eForm.graceMin.value,
      stopCpu: +eForm.stopCpu.value, stopRamGB: +eForm.stopRamGB.value, resumeAuto: eForm.resumeAuto.checked, catchOff: !eForm.catch.checked,
    }),
  });
  try {
    await api('PUT', '/api/settings', set);
    out.textContent = 'Saved.';
    refresh();
  } catch (err) {
    out.className = 'result error';
    out.textContent = err.message;
  }
});

const uForm = $('#usage-form');
uForm.addEventListener('submit', async (e) => {
  e.preventDefault();
  const out = $('#usage-result');
  out.className = 'result';
  try {
    await api('POST', '/api/usage', {
      tool: uForm.tool.value, pct: +uForm.pct.value,
      resetsAt: uForm.resets.value ? new Date(uForm.resets.value).toISOString() : undefined,
    });
    out.textContent = 'Saved. Warnings now start from ' + uForm.pct.value + '%.';
    refresh();
  } catch (err) {
    out.className = 'result error';
    out.textContent = err.message;
  }
});

// ---------- start ----------

route();
refresh();
setInterval(refresh, 5000);
