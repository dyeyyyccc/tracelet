// Builders for the components on the Doop canvas "tracelet view — web UI".
// Each takes the same props as its Doop component.

import { h, icon } from './dom.ts';
import type { DiffLine, FileDiff } from './diff.ts';
import { count } from './format.ts';

export type Tone = 'neutral' | 'add' | 'del' | 'loop' | 'accent';

export function badge(label: string, tone: Tone = 'neutral', title?: string): HTMLElement {
  return h('span', { class: 'badge', 'data-tone': tone, title }, label);
}

/** +4 −1. Binary files (-1 counts) read "binary". */
export function delta(add: number, del: number): HTMLElement {
  if (add < 0 || del < 0) return h('span', { class: 'delta muted' }, 'binary');
  return h('span', { class: 'delta' }, h('span', { class: 'add' }, `+${count(add)}`), h('span', { class: 'del' }, `−${count(del)}`));
}

export function kbd(key: string): HTMLElement {
  return h('kbd', { class: 'kbd' }, key);
}

export function meta(label: string, value: string | Node): HTMLElement {
  return h('div', { class: 'meta' }, h('div', { class: 'k lbl' }, label), h('div', { class: 'v', title: typeof value === 'string' ? value : undefined }, value));
}

export function tab(label: string, n: number, active: boolean, onclick: () => void, tone?: Tone): HTMLElement {
  return h(
    'button',
    { class: 'tab', 'data-active': String(active), 'data-tone': tone, role: 'tab', 'aria-selected': String(active), onclick },
    label,
    h('span', { class: 'n' }, String(n)),
  );
}

const halfCircle = 'M8 1.5a6.5 6.5 0 1 0 0 13 6.5 6.5 0 0 0 0-13Zm0 1.5v10a5 5 0 0 1 0-10Z';

export function topBar(repo: string, live: HTMLElement, onTheme: () => void): HTMLElement {
  return h(
    'header',
    { class: 'top' },
    h('a', { class: 'brand', href: '#/' }, 'tracelet', h('span', null, 'view')),
    repo ? h('span', { class: 'repo', title: repo }, tildify(repo)) : null,
    h('span', { class: 'sp' }),
    live,
    h('button', { class: 'theme', title: 'Toggle theme (t)', 'aria-label': 'Toggle theme', onclick: onTheme }, icon(halfCircle)),
  );
}

export type Mark = 'none' | 'loop' | 'rule';

export interface TimelineRowProps {
  time: string;
  kindLabel: string;
  text: string;
  detail: string;
  kind: 'prompt' | 'pass' | 'fail' | 'created' | 'modified' | 'deleted' | 'tool';
  mark: Mark;
  selected: boolean;
  title?: string;
}

export function timelineRow(p: TimelineRowProps, onclick: () => void): HTMLElement {
  return h(
    'button',
    { class: 'trow', 'data-kind': p.kind, 'data-mark': p.mark, 'data-selected': String(p.selected), title: p.title, onclick },
    h('span', { class: 'mk', title: p.mark === 'loop' ? 'part of a possible loop' : p.mark === 'rule' ? 'broke a repo rule' : undefined }),
    h('span', { class: 't' }, p.time),
    h('span', { class: 'k' }, p.kindLabel),
    h('span', { class: 'x' }, p.text),
    h('span', { class: 'd' }, p.detail),
  );
}

export function findingCard(
  p: { tone: 'loop' | 'del'; kind: string; severity: string; subject: string },
  ...body: (Node | null)[]
): HTMLElement {
  return h(
    'div',
    { class: 'fc', 'data-tone': p.tone },
    h('div', { class: 'hd' }, h('span', { class: 'kind' }, p.kind), h('span', { class: 'sev' }, p.severity)),
    h('div', { class: 'subj' }, p.subject),
    ...body,
  );
}

function diffLine(l: DiffLine): HTMLElement {
  return h(
    'div',
    { class: 'dl', 'data-kind': l.kind },
    h('span', { class: 'n' }, l.old ?? ''),
    h('span', { class: 'n' }, l.new ?? ''),
    h('span', { class: 's' }),
    h('span', { class: 'c' }, l.text),
  );
}

/** Lines past this are cut, so one huge generated file can't freeze the page. */
const maxLines = 5000;

/** A parsed diff. withHeaders adds a header per file (for multi-file diffs). */
export function diffView(files: FileDiff[], withHeaders: boolean): HTMLElement {
  if (files.length === 0) return h('div', { class: 'diff-msg' }, 'No changes.');
  let budget = maxLines;
  return h(
    'div',
    { class: 'diff' },
    files.map((f) => {
      const lines = f.lines.slice(0, Math.max(0, budget));
      budget -= f.lines.length;
      const cut = f.lines.length - lines.length;
      return h(
        'section',
        { class: 'dfile' },
        withHeaders
          ? h('div', { class: 'dfile-head' }, h('span', null, f.path), delta(f.insertions, f.deletions), f.note ? h('span', { class: 'note' }, f.note) : null)
          : null,
        f.note === 'binary' && lines.length === 0 ? h('div', { class: 'diff-msg' }, 'Binary file changed.') : null,
        lines.map(diffLine),
        cut > 0 ? h('div', { class: 'diff-msg' }, `${count(cut)} more lines not shown. Use \`tracelet diff\` for the whole diff.`) : null,
      );
    }),
  );
}

/** /home/me/code/x → ~/code/x is not knowable in the browser, so only shorten common home prefixes. */
export function tildify(path: string): string {
  const m = /^(\/home\/[^/]+|\/Users\/[^/]+|\/root)(\/.*)?$/.exec(path);
  return m ? `~${m[2] ?? ''}` : path;
}

export function basename(path: string): string {
  const parts = path.replace(/\/+$/, '').split('/');
  return parts[parts.length - 1] || path;
}
