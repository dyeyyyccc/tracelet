// The sessions list: every recorded session, newest first.

import type { Session, SessionList } from '../api.ts';
import { h } from '../dom.ts';
import { cost, count, duration, plural, when } from '../format.ts';
import { badge, basename, kbd } from '../ui.ts';

export interface SessionsProps {
  list: SessionList;
  all: boolean;
  /** Repo `tracelet view` started in; "" outside a repo (then only "all" works). */
  homeRepo: string;
  selected: number; // session ID
  onAll: (all: boolean) => void;
  onSelect: (id: number) => void;
}

export function sessionsView(p: SessionsProps): HTMLElement {
  const { sessions } = p.list;
  return h(
    'main',
    { class: 'page' },
    h(
      'section',
      { class: 'head' },
      h(
        'div',
        null,
        h('div', { class: 'lbl eyebrow' }, 'Sessions'),
        p.all
          ? h('h1', null, 'What your agents did, across every repo')
          : h('h1', null, 'What your agents did to ', h('span', { class: 'mono' }, basename(p.list.repo))),
      ),
      weekStats(sessions),
    ),
    h(
      'div',
      { class: 'filters' },
      p.homeRepo
        ? h('button', { class: 'filter', 'aria-pressed': String(!p.all), onclick: () => p.onAll(false) }, 'this repo')
        : null,
      h('button', { class: 'filter', 'aria-pressed': String(p.all), onclick: () => p.onAll(true) }, 'all repos'),
      h('span', { class: 'grow' }),
      h('span', { class: 'muted mono small' }, 'newest first'),
    ),
    h(
      'div',
      { class: 'table', role: 'list' },
      h(
        'div',
        { class: 'shead lbl' },
        h('span', null, '#'),
        h('span', null, p.all ? 'Label · repo · command' : 'Label · command'),
        h('span', { class: 'r' }, 'Flags'),
        h('span', null, 'Files'),
        h('span', { class: 'r' }, 'Cost'),
        h('span', { class: 'r' }, 'Time'),
        h('span', null, 'Started'),
        h('span', null, 'Exit'),
      ),
      sessions.length === 0
        ? h(
            'div',
            { class: 'empty' },
            'No sessions recorded ',
            p.all ? 'yet' : 'in this repo yet',
            '. Record one with ',
            h('code', null, 'tracelet run -- claude'),
            '; it shows up here on its own.',
          )
        : sessions.map((s) => sessionRow(s, p.all, s.id === p.selected, () => p.onSelect(s.id))),
    ),
    h(
      'footer',
      { class: 'foot' },
      h('span', null, kbd('j'), kbd('k'), ' move'),
      h('span', null, kbd('↵'), ' open'),
      p.homeRepo ? h('span', null, kbd('a'), ' all repos') : null,
      h('span', null, kbd('t'), ' theme'),
      h('span', { class: 'grow' }),
      h('span', null, `tracelet view · ${location.host}`),
    ),
  );
}

export type Status = 'pass' | 'fail' | 'running' | 'unfinished';

export function status(s: Session): Status {
  if (s.running) return 'running';
  if (s.ended_at === null || s.exit_code === null) return 'unfinished';
  return s.exit_code === 0 ? 'pass' : 'fail';
}

export function exitText(s: Session): string {
  switch (status(s)) {
    case 'running':
      return 'recording';
    case 'unfinished':
      return 'unfinished';
  }
  return `exit ${s.exit_code}`;
}

/** Duration so far for a running session; "—" for one that never finished. */
export function sessionDuration(s: Session): string {
  return s.ended_at === null && !s.running ? '—' : duration(s.duration_ms);
}

function sessionRow(s: Session, all: boolean, selected: boolean, onFocus: () => void): HTMLElement {
  // An unfinished session's changes so far come from its timeline; with no
  // timeline there is nothing to count.
  const noChanges = s.ended_at === null && s.files_changed === 0;
  const cmd = s.command.join(' ');
  return h(
    'a',
    {
      class: 'srow',
      href: `#/s/${s.id}`,
      role: 'listitem',
      'data-id': s.id,
      'data-status': status(s),
      'data-selected': String(selected),
      onfocus: onFocus,
    },
    h('span', { class: 'id' }, `#${s.id}`),
    h(
      'span',
      { class: 'main' },
      s.label ? h('span', { class: 'label' }, s.label) : h('span', { class: 'label none' }, 'no label'),
      h('span', { class: 'cmd', title: all ? `${s.repo}\n${cmd}` : cmd }, all ? `${basename(s.repo)} · ${cmd}` : cmd),
    ),
    h('span', { class: 'flags' }, flagBadges(s)),
    h(
      'span',
      { class: 'files' },
      noChanges
        ? '—'
        : [
            `${s.files_changed} ${plural(s.files_changed, 'file', 'files')} `,
            h('span', { class: 'add' }, `+${count(s.insertions)}`),
            ' ',
            h('span', { class: 'del' }, `−${count(s.deletions)}`),
          ],
    ),
    h('span', { class: 'cost' }, s.cost_usd === null ? '—' : cost(s.cost_usd)),
    h('span', { class: 'dur' }, sessionDuration(s)),
    h('span', { class: 'when', title: new Date(s.started_at).toLocaleString() }, when(s.started_at)),
    h('span', { class: 'exit' }, h('i'), exitText(s)),
  );
}

export function flagBadges(s: Session): HTMLElement[] {
  const out: HTMLElement[] = [];
  if (s.loops) out.push(badge(`↻ ${s.loops} ${plural(s.loops, 'loop', 'loops')}`, 'loop', 'possible loops'));
  if (s.rules) out.push(badge(`! ${s.rules} ${plural(s.rules, 'rule', 'rules')}`, 'del', 'broken repo rules'));
  return out;
}

function weekStats(sessions: Session[]): HTMLElement {
  const since = Date.now() - 7 * 86_400_000;
  const week = sessions.filter((s) => Date.parse(s.started_at) >= since);
  let add = 0;
  let del = 0;
  let usd = 0;
  let priced = false;
  for (const s of week) {
    add += s.insertions;
    del += s.deletions;
    if (s.cost_usd !== null) {
      usd += s.cost_usd;
      priced = true;
    }
  }
  return h(
    'div',
    { class: 'stats' },
    h('div', null, h('div', { class: 'lbl' }, 'Last 7 days'), h('b', null, String(week.length)), ` ${plural(week.length, 'run', 'runs')}`),
    h('div', null, h('div', { class: 'lbl' }, 'Changed'), h('b', { class: 'add' }, `+${count(add)}`), ' ', h('b', { class: 'del' }, `−${count(del)}`)),
    h('div', null, h('div', { class: 'lbl' }, 'Spent'), h('b', null, priced ? cost(usd) : '—')),
  );
}
