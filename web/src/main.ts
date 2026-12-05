// tracelet view: a hash-routed single page over the local API.
//   #/            sessions in this repo     #/all          every repo
//   #/s/3         session 3's timeline      #/s/3/files    .../loops  .../rules  .../diff

import './styles.css';
import { api, type Info, type SessionList } from './api.ts';
import { h, mount } from './dom.ts';
import { plural } from './format.ts';
import { topBar } from './ui.ts';
import { SessionView, tickElapsed, type Tab } from './views/session.ts';
import { sessionsView } from './views/sessions.ts';

/** How often the list refreshes, and a session while it is recording. */
const listPollMs = 2000;
const livePollMs = 1000;

type Route = { name: 'list'; all: boolean } | { name: 'session'; id: number; tab: Tab };

const app = document.getElementById('app')!;
const live = h('span', { class: 'live' }, h('i'), h('span', null, 'connecting…'));
const content = h('div', { class: 'content' });

let info: Info = { repo: '', version: '' };
let route: Route = { name: 'list', all: false };
let list: SessionList | null = null;
let listSel = 0;
let session: SessionView | null = null;
let timer = 0;

function parse(hash: string): Route {
  const m = /^#\/s\/(\d+)(?:\/(files|loops|rules|turns|diff))?\/?$/.exec(hash);
  if (m) return { name: 'session', id: Number(m[1]), tab: (m[2] as Tab | undefined) ?? 'timeline' };
  return { name: 'list', all: hash === '#/all' || !info.repo };
}

function navigate(hash: string): void {
  if (location.hash === hash) void onRoute();
  else location.hash = hash;
}

async function onRoute(): Promise<void> {
  const prev = route;
  route = parse(location.hash);
  app.classList.toggle('fill', route.name === 'session');

  if (route.name === 'list') {
    session = null;
    document.title = 'tracelet view';
    if (prev.name !== 'list' || prev.all !== route.all) list = null;
    renderList();
    await refresh();
    return;
  }
  if (session && session.id === route.id) {
    session.setTab(route.tab);
    return;
  }
  session = new SessionView(route.id, route.tab, info.repo, navigate);
  mount(content, session.el);
  window.scrollTo(0, 0);
  await refresh();
}

/** Fetches what the current page shows; errors go to the live indicator. */
async function refresh(): Promise<void> {
  clearTimeout(timer);
  const r = route;
  try {
    if (r.name === 'list') {
      const l = await api.sessions(r.all);
      if (route !== r) return;
      list = l;
      if (!l.sessions.some((s) => s.id === listSel)) listSel = l.sessions[0]?.id ?? 0;
      renderList();
      setLive('ok', `watching · ${l.sessions.length} ${plural(l.sessions.length, 'session', 'sessions')}`);
    } else if (session) {
      const s = session;
      await s.load();
      if (session !== s) return;
      document.title = `#${s.id} · tracelet view`;
      setLive('ok', s.running ? 'recording…' : 'watching');
    }
  } catch (err) {
    if (route !== r) return;
    if (r.name === 'session' && session) {
      // A session that can't load (deleted, bad ID) gets a page saying so.
      mount(content, h('main', { class: 'page error' }, h('h1', null, `Session #${r.id}`), h('p', null, (err as Error).message), h('p', null, h('a', { href: '#/' }, '← all sessions'))));
      session = null;
    }
    setLive('error', navigator.onLine ? 'tracelet view stopped?' : 'offline');
  }
  // Poll the list, and a session while it is still recording.
  if (r.name === 'list' || session?.running) {
    // A hidden tab stops polling; visibilitychange starts it again.
    timer = window.setTimeout(() => !document.hidden && void refresh(), r.name === 'list' ? listPollMs : livePollMs);
  }
}

function renderList(): void {
  if (route.name !== 'list') return;
  if (!list) {
    mount(content, h('main', { class: 'page' }, h('div', { class: 'empty pad-lg' }, 'Loading sessions…')));
    return;
  }
  const focused = document.activeElement instanceof HTMLElement ? document.activeElement.dataset.id : undefined;
  mount(
    content,
    sessionsView({
      list,
      all: route.all,
      homeRepo: info.repo,
      selected: listSel,
      onAll: (all) => navigate(all ? '#/all' : '#/'),
      onSelect: (id) => selectListRow(id, false),
    }),
  );
  // Keep keyboard focus across refreshes.
  if (focused) content.querySelector<HTMLElement>(`.srow[data-id="${focused}"]`)?.focus({ preventScroll: true });
}

function selectListRow(id: number, focus: boolean): void {
  listSel = id;
  content.querySelectorAll<HTMLElement>('.srow').forEach((el) => {
    const on = el.dataset.id === String(id);
    el.dataset.selected = String(on);
    if (on && focus) {
      el.focus({ preventScroll: true });
      el.scrollIntoView({ block: 'nearest' });
    }
  });
}

function setLive(state: 'ok' | 'error', text: string): void {
  live.dataset.state = state;
  live.lastElementChild!.textContent = text;
}

function toggleTheme(): void {
  const root = document.documentElement;
  const current = root.dataset.theme ?? (matchMedia('(prefers-color-scheme: dark)').matches ? 'dark' : 'light');
  const next = current === 'dark' ? 'light' : 'dark';
  root.dataset.theme = next;
  try {
    localStorage.setItem('tracelet-theme', next);
  } catch {
    // Private mode: the toggle still works for this page.
  }
}

function onKey(e: KeyboardEvent): void {
  if (e.metaKey || e.ctrlKey || e.altKey) return;
  const t = e.target as HTMLElement;
  if (t.closest('input, textarea, select, [contenteditable]') && e.key !== 'Escape') return;
  if (e.key === 't') {
    toggleTheme();
    return;
  }
  if (route.name === 'session') {
    if (session?.key(e)) e.preventDefault();
    return;
  }
  if (!list) return;
  const ids = list.sessions.map((s) => s.id);
  const i = ids.indexOf(listSel);
  switch (e.key) {
    case 'j':
    case 'ArrowDown':
      if (ids.length) selectListRow(ids[Math.min(ids.length - 1, i + 1)], true);
      break;
    case 'k':
    case 'ArrowUp':
      if (ids.length) selectListRow(ids[Math.max(0, i - 1)], true);
      break;
    case 'Enter':
      if (listSel) navigate(`#/s/${listSel}`);
      break;
    case 'a':
      if (info.repo) navigate(route.all ? '#/' : '#/all');
      break;
    default:
      return;
  }
  e.preventDefault();
}

async function start(): Promise<void> {
  try {
    info = await api.info();
  } catch {
    // Keep going: the first refresh reports the error.
  }
  mount(app, topBar(info.repo, live, toggleTheme), content);
  addEventListener('hashchange', () => void onRoute());
  addEventListener('keydown', onKey);
  setInterval(() => tickElapsed(content), 1000);
  document.addEventListener('visibilitychange', () => {
    if (!document.hidden) void refresh();
  });
  await onRoute();
}

void start();
