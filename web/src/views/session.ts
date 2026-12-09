// One session: header, then Timeline / Files / Loops / Rules tabs, and the
// full diff.

import { api, type Detail, type DiffResult, type Row } from '../api.ts';
import { parseDiff } from '../diff.ts';
import { h, mount } from '../dom.ts';
import { cost, duration, offset, plural, tokens } from '../format.ts';
import {
  badge,
  basename,
  delta,
  diffView,
  findingCard,
  kbd,
  meta,
  tab,
  timelineRow,
  type Mark,
  type TimelineRowProps,
} from '../ui.ts';
import { exitText, sessionDuration, status } from './sessions.ts';

export type Tab = 'timeline' | 'files' | 'loops' | 'rules' | 'turns' | 'diff';
const tabs: Tab[] = ['timeline', 'files', 'loops', 'rules', 'turns'];

export class SessionView {
  readonly el = h('main', { class: 'page' });
  private detail: Detail | null = null;
  private detailJSON = '';
  private sel = 0;
  /** The selected row of each tab, kept while switching tabs. */
  private sels = new Map<Tab, number>();
  private verbose = false;
  private diffs = new Map<string, Promise<DiffResult>>();
  private renderToken = 0;

  constructor(
    readonly id: number,
    private tab: Tab,
    private homeRepo: string,
    private navigate: (hash: string) => void,
  ) {}

  /** Loads (or reloads) the session; re-renders only when something changed. */
  async load(): Promise<void> {
    const d = await api.session(this.id, this.verbose);
    // A running session's duration changes on every load; that alone
    // isn't worth a re-render.
    const json = JSON.stringify({ ...d, session: { ...d.session, duration_ms: 0 } });
    if (json === this.detailJSON) return;
    const prev = this.detail;
    this.detail = d;
    this.detailJSON = json;
    if (prev?.session.ended_at === null) {
      // Net changes move while recording; a step's own diff never does.
      for (const k of [...this.diffs.keys()]) if (!k.startsWith('step:')) this.diffs.delete(k);
    }
    if (!prev) {
      this.sel = d.session.running ? Math.max(0, d.timeline.length - 1) : this.firstInterestingRow();
    } else if (this.tab === 'timeline' && prev.session.running && this.sel >= prev.timeline.length - 1) {
      // On the newest step (or none yet): follow new ones as they arrive.
      this.sel = Math.max(0, d.timeline.length - 1);
    }
    this.render();
  }

  get running(): boolean {
    return this.detail?.session.running ?? false;
  }

  setTab(t: Tab): void {
    if (t === this.tab) return;
    this.sels.set(this.tab, this.sel);
    this.tab = t;
    this.sel = this.sels.get(t) ?? (t === 'timeline' ? this.firstInterestingRow() : 0);
    this.render();
  }

  /** Keyboard handling; returns true when the key was used. */
  key(e: KeyboardEvent): boolean {
    const d = this.detail;
    if (!d) return false;
    const n = this.tab === 'timeline' ? d.timeline.length : this.tab === 'files' ? d.files.length : 0;
    switch (e.key) {
      case 'j':
      case 'ArrowDown':
        if (n === 0) return false;
        this.select(Math.min(n - 1, this.sel + 1));
        return true;
      case 'k':
      case 'ArrowUp':
        if (n === 0) return false;
        this.select(Math.max(0, this.sel - 1));
        return true;
      case 'g':
        if (n) this.select(0);
        return n > 0;
      case 'G':
        if (n) this.select(n - 1);
        return n > 0;
      case 'Tab': {
        const i = tabs.indexOf(this.tab as Tab);
        const next = tabs[(Math.max(0, i) + (e.shiftKey ? tabs.length - 1 : 1)) % tabs.length];
        this.navigate(this.hash(next));
        return true;
      }
      case '1':
      case '2':
      case '3':
      case '4':
      case '5':
        this.navigate(this.hash(tabs[Number(e.key) - 1]));
        return true;
      case 'v':
        this.toggleVerbose();
        return true;
      case 'd':
        this.navigate(this.hash('diff'));
        return true;
      case 'Escape':
        this.navigate(this.tab === 'diff' ? this.hash('timeline') : '#/');
        return true;
    }
    return false;
  }

  private hash(t: Tab): string {
    return t === 'timeline' ? `#/s/${this.id}` : `#/s/${this.id}/${t}`;
  }

  private toggleVerbose(): void {
    const row = this.tab === 'timeline' ? this.detail?.timeline[this.sel] : undefined;
    this.verbose = !this.verbose;
    void this.load().then(() => {
      if (row) this.jumpTo(row.step?.seq, row.action?.seq, false);
    });
  }

  /** Opens the timeline at a file step or an action, turning on "all tools" if it is hidden. */
  private jumpTo(step: number | undefined, action: number | undefined, allowVerbose = true): void {
    const d = this.detail;
    if (!d) return;
    const i = d.timeline.findIndex((r) => (step !== undefined && r.step?.seq === step) || (action !== undefined && r.action?.seq === action));
    if (i < 0) {
      if (allowVerbose && !this.verbose) {
        this.verbose = true;
        void this.load().then(() => this.jumpTo(step, action, false));
      }
      return;
    }
    if (this.tab !== 'timeline') {
      this.sels.set(this.tab, this.sel);
      this.tab = 'timeline';
      this.navigate(this.hash('timeline'));
    }
    this.sel = i;
    this.render();
  }

  private firstInterestingRow(): number {
    // Start on the first file change: its diff is what most people open first.
    const i = this.detail?.timeline.findIndex((r) => r.step) ?? -1;
    return Math.max(0, i);
  }

  private select(i: number): void {
    if (i === this.sel) return;
    this.sel = i;
    const rows = this.el.querySelectorAll<HTMLElement>('.split > .left > [data-selected]');
    rows.forEach((r, j) => (r.dataset.selected = String(j === i)));
    rows[i]?.scrollIntoView({ block: 'nearest' });
    this.renderDetailPane();
  }

  // ---------- rendering ----------

  private render(): void {
    const d = this.detail;
    if (!d) return;
    this.renderToken++;
    let body: HTMLElement;
    switch (this.tab) {
      case 'files':
        body = this.splitView(d.files.length === 0 ? [h('div', { class: 'empty pad' }, 'No files changed.')] : this.fileRows(d));
        break;
      case 'loops':
        body = this.loopsView(d);
        break;
      case 'rules':
        body = this.rulesView(d);
        break;
      case 'turns':
        body = this.turnsView(d);
        break;
      case 'diff':
        body = h('div', { class: 'split one' }, h('div', { class: 'right' }));
        break;
      default:
        body = this.splitView(d.timeline.length === 0 ? [this.emptyTimeline(d)] : this.timelineRows(d));
    }
    mount(this.el, this.header(d), body, this.footer());
    this.renderDetailPane();
    this.el.querySelector('[data-selected="true"]')?.scrollIntoView({ block: 'nearest' });
  }

  private header(d: Detail): HTMLElement {
    const s = d.session;
    const title = s.label || s.command.join(' ') || `session ${s.id}`;
    const st = status(s);
    const loopCount = d.loops.reduce((n, g) => n + g.findings.length, 0);
    const metas: HTMLElement[] = [];
    if (s.repo !== this.homeRepo) metas.push(meta('Repo', basename(s.repo)));
    metas.push(meta('Command', s.command.join(' ') || '—'));
    if (d.agents.length) metas.push(meta('Agent', [d.agents.join(', '), ...(d.models.length ? [d.models.join(', ')] : [])].join(' · ')));
    metas.push(meta('Duration', st === 'running' ? h('span', { class: 'elapsed', 'data-since': s.started_at }, sessionDuration(s)) : sessionDuration(s)));
    metas.push(
      meta(
        'Changes',
        s.ended_at === null && s.files_changed === 0
          ? '—'
          : h('span', null, `${s.files_changed} ${plural(s.files_changed, 'file', 'files')}${s.ended_at === null ? ' so far' : ''} · `, delta(s.insertions, s.deletions)),
      ),
    );
    if (d.usage && (d.usage.input || d.usage.output || d.usage.cache_read || d.usage.cache_write)) {
      const u = d.usage;
      metas.push(meta('Tokens', `${tokens(u.output)} out · ${tokens(u.input)} in · ${tokens(u.cache_read)} cache`));
    }
    if (s.cost_usd !== null) metas.push(meta('Cost', cost(s.cost_usd)));
    if (d.web && d.web.fetches) {
      const parts = [`${d.web.fetches} ${plural(d.web.fetches, 'fetch', 'fetches')}`];
      if (d.web.failed) parts.push(`${d.web.failed} failed`);
      if (d.web.domains.length) parts.push(d.web.domains.join(', '));
      metas.push(meta('Web', parts.join(' · ')));
    }
    metas.push(meta('Started', new Date(s.started_at).toLocaleString()));

    return h(
      'section',
      { class: 'shead-block' },
      h('a', { class: 'back', href: '#/' }, '← sessions'),
      h(
        'div',
        { class: 'title' },
        h('span', { class: 'num' }, `#${s.id}`),
        h('h1', null, title),
        statusBadge(s),
      ),
      h('div', { class: 'metas' }, metas),
      this.summary(d, loopCount),
      h(
        'nav',
        { class: 'tabs', role: 'tablist' },
        tab('Timeline', d.timeline.length, this.tab === 'timeline', () => this.navigate(this.hash('timeline'))),
        tab('Files', d.files.length, this.tab === 'files', () => this.navigate(this.hash('files'))),
        tab('Loops', loopCount, this.tab === 'loops', () => this.navigate(this.hash('loops')), loopCount ? 'loop' : undefined),
        tab('Rules', d.rules.length, this.tab === 'rules', () => this.navigate(this.hash('rules')), d.rules.length ? 'del' : undefined),
        tab('Turns', d.turns.length, this.tab === 'turns', () => this.navigate(this.hash('turns'))),
        this.tab === 'timeline' && (d.hidden > 0 || this.verbose)
          ? h(
              'label',
              { class: 'toggle', title: 'Show reads, searches and other tool calls (v)' },
              h('input', { type: 'checkbox', checked: this.verbose, onchange: () => this.toggleVerbose() }),
              this.verbose ? 'all tools' : `all tools (+${d.hidden})`,
            )
          : this.tab === 'diff'
            ? h('span', { class: 'toggle' }, h('span', { class: 'tab static', 'data-active': 'true' }, 'Full diff'))
            : null,
      ),
    );
  }

  /** The line under the header: broken rules first, as they matter more than possible loops. */
  private summary(d: Detail, loopCount: number): HTMLElement | null {
    if (d.rules_error) return h('div', { class: 'notice', 'data-tone': 'loop' }, h('strong', null, 'rules not checked'), d.rules_error);
    if (d.rules.length) {
      const r = d.rules[0];
      return h(
        'div',
        { class: 'notice', 'data-tone': 'del' },
        h('strong', null, `! ${d.rules.length} broken ${plural(d.rules.length, 'rule', 'rules')}`),
        h('span', { class: 'mono' }, r.paths.join(', ')),
        h('span', null, r.detail),
        loopCount ? h('span', { class: 'muted' }, `· ${loopCount} possible ${plural(loopCount, 'loop', 'loops')}`) : null,
      );
    }
    if (loopCount) {
      const g = d.loops[0];
      return h(
        'div',
        { class: 'notice', 'data-tone': 'loop' },
        h('strong', null, `↻ ${loopCount} possible ${plural(loopCount, 'loop', 'loops')}`),
        h('span', { class: 'mono' }, unquote(g.subject)),
        h('span', { class: 'muted' }, g.findings[0].message),
      );
    }
    if (d.loops_error) return h('div', { class: 'notice' }, d.loops_error);
    return null;
  }

  private splitView(left: HTMLElement[]): HTMLElement {
    return h('div', { class: 'split' }, h('div', { class: 'left', role: 'listbox' }, left), h('div', { class: 'right' }));
  }

  private emptyTimeline(d: Detail): HTMLElement {
    return h(
      'div',
      { class: 'empty pad' },
      d.session.running
        ? 'Recording… steps show up here as the agent works.'
        : d.session.ended_at === null
          ? 'This session never finished: its recorder stopped (e.g. was killed) before anything was recorded.'
          : 'No timeline: this session was recorded with --no-watch, or nothing changed.',
    );
  }

  private timelineRows(d: Detail): HTMLElement[] {
    const total = d.session.running
      ? Date.now() - Date.parse(d.session.started_at)
      : d.session.duration_ms || (d.timeline.at(-1)?.offset_ms ?? 0);
    return d.timeline.map((r, i) => timelineRow(rowProps(r, total, i === this.sel), () => this.select(i)));
  }

  private fileRows(d: Detail): HTMLElement[] {
    return d.files.map((f, i) =>
      h(
        'button',
        { class: 'frow', 'data-status': fileStatus(f.status), 'data-selected': String(i === this.sel), onclick: () => this.select(i) },
        h('span', { class: 'st' }, fileStatus(f.status)),
        h('span', { class: 'p', title: f.path }, f.path),
        delta(f.insertions, f.deletions),
        h('span', { class: 'e' }, f.edits ? `${f.edits} ${plural(f.edits, 'edit', 'edits')}` : ''),
      ),
    );
  }

  /** Fills the right-hand pane for the selected row (or the full diff). */
  private renderDetailPane(): void {
    const pane = this.el.querySelector<HTMLElement>('.split > .right');
    const d = this.detail;
    if (!pane || !d) return;
    const token = ++this.renderToken;
    const show = (head: HTMLElement | null, key: string, get: () => Promise<DiffResult>, headers: boolean) => {
      const body = h('div', { class: 'diff-msg' }, 'Loading diff…');
      mount(pane, head, h('div', { class: 'detail-scroll' }, body));
      this.diff(key, get).then(
        (res) => {
          if (token !== this.renderToken) return;
          body.replaceWith(res.error ? h('div', { class: 'diff-msg' }, res.error) : diffView(parseDiff(res.diff), headers));
        },
        (err: Error) => token === this.renderToken && body.replaceWith(h('div', { class: 'diff-msg' }, err.message)),
      );
    };

    if (this.tab === 'diff') {
      show(
        h('div', { class: 'detail-head' }, h('span', { class: 'lbl' }, 'Full diff'), h('span', { class: 'sp' }), h('a', { href: this.hash('timeline') }, '← timeline')),
        'full',
        () => api.fullDiff(this.id),
        true,
      );
      return;
    }
    if (this.tab === 'files') {
      const f = d.files[this.sel];
      if (!f) return mount(pane);
      show(
        h('div', { class: 'detail-head' }, h('span', { class: 'lbl' }, 'Net change'), h('span', { class: 'path', title: f.path }, f.path), delta(f.insertions, f.deletions), h('span', { class: 'sp' }), h('a', { href: this.hash('diff') }, 'full diff →')),
        `path:${f.path}`,
        () => api.fileDiff(this.id, f.path),
        false,
      );
      return;
    }
    const r = d.timeline[this.sel];
    if (!r) return mount(pane);
    if (r.step) {
      const st = r.step;
      const via = st.caused_by
        ? h(
            'a',
            {
              class: 'via',
              href: '#',
              title: st.caused_by.summary,
              onclick: (e: Event) => (e.preventDefault(), this.jumpTo(undefined, st.caused_by!.seq)),
            },
            `via ${st.caused_by.tool || st.caused_by.kind}`,
          )
        : null;
      show(
        h('div', { class: 'detail-head' }, h('span', { class: 'lbl' }, `Step ${st.seq}`), h('span', { class: 'path', title: st.path }, st.path), delta(st.insertions, st.deletions), via, h('span', { class: 'sp' }), h('a', { href: this.hash('diff') }, 'full diff →')),
        `step:${st.seq}`,
        () => api.stepDiff(this.id, st.seq),
        false,
      );
      return;
    }
    if (r.action) mount(pane, ...actionDetail(r));
  }

  private diff(key: string, get: () => Promise<DiffResult>): Promise<DiffResult> {
    let p = this.diffs.get(key);
    if (!p) {
      p = get();
      this.diffs.set(key, p);
      p.catch(() => this.diffs.delete(key));
    }
    return p;
  }

  private loopsView(d: Detail): HTMLElement {
    const main =
      d.loops_error
        ? [h('div', { class: 'notice' }, d.loops_error)]
        : d.loops.length === 0
          ? [h('div', { class: 'notice' }, 'No possible loops in this session.')]
          : d.loops.map((g) =>
              findingCard(
                { tone: 'loop', kind: [...new Set(g.findings.map((f) => f.kind))].join(' · '), severity: g.severity, subject: unquote(g.subject) },
                ...g.findings.map((f) =>
                  h(
                    'div',
                    { class: 'sub' },
                    h('p', { class: 'msg' }, g.findings.length > 1 ? `${f.kind}: ${f.message}` : f.message),
                    this.refs(d, f.steps, f.actions),
                  ),
                ),
              ),
            );
    return h(
      'div',
      { class: 'findings' },
      h('div', { class: 'fcol' }, h('div', { class: 'lbl' }, 'Possible loops · hints, not verdicts'), main,
        d.loops_incomplete ? h('p', null, 'Some checks were skipped: earlier file contents are no longer in the repo.') : null),
      h(
        'aside',
        { class: 'fcol' },
        h('div', { class: 'lbl' }, 'What tracelet looks for'),
        h('p', null, h('b', null, 'revert'), ': a file went back to earlier content. ', h('b', null, 'rewrite'), ': 3+ edits in a row to the same lines. ',
          h('b', null, 'ping-pong'), ': round trips between two files. ', h('b', null, 'churn'), ': many edits for little net change. ',
          h('b', null, 'failing'), ': the same command, search or tool failed 3+ times. ',
          h('b', null, 'refetch'), ': the same URL or query was fetched 3+ times.'),
        h('p', null, 'Iterating is normal; these flag patterns worth a second look.'),
      ),
    );
  }

  private rulesView(d: Detail): HTMLElement {
    const main = d.rules_error
      ? [h('div', { class: 'notice', 'data-tone': 'loop' }, h('strong', null, 'rules not checked'), d.rules_error)]
      : !d.rules_from
        ? [h('div', { class: 'notice' }, 'This repo had no ', h('code', null, '.tracelet.yml'), ' when the session started.')]
        : d.rules.length === 0
          ? [h('div', { class: 'notice' }, 'No rules broken.')]
          : d.rules.map((r) =>
              findingCard(
                { tone: 'del', kind: `rule: ${r.rule}`, severity: 'broken', subject: r.paths.join(', ') },
                h('p', { class: 'msg' }, r.detail),
                r.message ? h('p', { class: 'why' }, r.message) : null,
                this.refs(d, r.steps, []),
              ),
            );
    return h(
      'div',
      { class: 'findings' },
      h('div', { class: 'fcol' }, h('div', { class: 'lbl' }, d.rules_from ? `Repo rules · ${d.rules_from}` : 'Repo rules'), main),
      h(
        'aside',
        { class: 'fcol' },
        h('div', { class: 'lbl' }, 'About rules'),
        h('p', null, 'Rules come from the repo as it was when the session started, so an agent can’t turn one off by editing the file.'),
        h('p', null, 'Check the file with ', h('code', { class: 'mono' }, 'tracelet rules'), '.'),
      ),
    );
  }

  private turnsView(d: Detail): HTMLElement {
    const main =
      d.turns.length === 0
        ? [h('div', { class: 'notice' }, 'No turns recorded for this session.')]
        : d.turns.map((t) => {
            const parts: string[] = [];
            if (t.duration_ms > 0) parts.push(duration(t.duration_ms));
            if (t.files.length) parts.push(`${t.files.length} ${plural(t.files.length, 'file', 'files')}`);
            if (t.usage && t.usage.output > 0) parts.push(`${tokens(t.usage.output)} out`);
            if (t.cost_usd !== null) parts.push(`${t.cost_estimated ? '~' : ''}${cost(t.cost_usd)}`);
            return h(
              'article',
              { class: 'tcard' },
              h(
                'div',
                { class: 'hd' },
                h('span', { class: 'kind' }, `Turn #${t.number}`),
                h('span', { class: 'sev' }, parts.join(' · ')),
              ),
              h('div', { class: 'tprompt' }, t.prompt ? `“${t.prompt}”` : '(activity before first prompt)'),
              t.replies.length
                ? h(
                    'div',
                    { class: 'treply' },
                    h('div', { class: 'lbl' }, 'Assistant'),
                    ...t.replies.map((txt) => h('pre', null, txt)),
                  )
                : null,
              t.thoughts.length
                ? h(
                    'details',
                    { class: 'tthought' },
                    h('summary', null, `Reasoning (${t.thoughts.length})`),
                    ...t.thoughts.map((txt) => h('pre', null, txt)),
                  )
                : null,
              this.refs(d, t.steps, t.commands),
            );
          });
    return h(
      'div',
      { class: 'findings single' },
      h('div', { class: 'fcol' }, h('div', { class: 'lbl' }, 'Turns · prompt, reasoning, cost and changes'), main),
    );
  }

  /** Links from a finding to the timeline rows it involves. */
  private refs(d: Detail, steps: number[], actions: number[]): HTMLElement | null {
    if (steps.length === 0 && actions.length === 0) return null;
    const total = d.session.duration_ms;
    const links: HTMLElement[] = [];
    for (const s of steps) {
      links.push(h('a', { href: '#', onclick: (e: Event) => (e.preventDefault(), this.jumpTo(s, undefined)) }, `step ${s}`));
    }
    for (const a of actions) {
      const row = d.timeline.find((r) => r.action?.seq === a);
      links.push(
        h('a', { href: '#', onclick: (e: Event) => (e.preventDefault(), this.jumpTo(undefined, a)) }, row ? `ran ${offset(row.offset_ms, total)}` : `action ${a}`),
      );
    }
    return h('div', { class: 'steps' }, 'jump to', links);
  }

  private footer(): HTMLElement {
    return h(
      'footer',
      { class: 'foot' },
      h('span', null, kbd('j'), kbd('k'), ' move'),
      h('span', null, kbd('tab'), ' switch'),
      h('span', null, kbd('v'), ' all tools'),
      h('span', null, kbd('d'), ' full diff'),
      h('span', null, kbd('esc'), ' back'),
      h('span', { class: 'grow' }),
      h('span', null, `tracelet view · ${location.host}`),
    );
  }
}

function statusBadge(s: Detail['session']): HTMLElement {
  switch (status(s)) {
    case 'pass':
      return badge(`✓ ${exitText(s)}`, 'add');
    case 'fail':
      return badge(`✗ ${exitText(s)}`, 'del');
    case 'running':
      return badge('● recording', 'accent', 'tracelet run is still recording this session');
    default:
      return badge('◌ unfinished', 'loop', 'The recorder stopped before the session ended, e.g. it was killed');
  }
}

/** Keeps a running session's duration ticking between loads. */
export function tickElapsed(root: ParentNode): void {
  root.querySelectorAll<HTMLElement>('.elapsed[data-since]').forEach((el) => {
    el.textContent = duration(Date.now() - Date.parse(el.dataset.since!));
  });
}

function rowProps(r: Row, totalMs: number, selected: boolean): TimelineRowProps {
  const mark: Mark = r.rule ? 'rule' : r.loop ? 'loop' : 'none';
  const time = offset(r.offset_ms, totalMs);
  if (r.step) {
    return { time, kindLabel: r.kind, text: r.step.path, detail: deltaText(r.step.insertions, r.step.deletions), kind: r.kind as TimelineRowProps['kind'], mark, selected };
  }
  const a = r.action!;
  const withSubagent = (d: string) => (a.subagent ? [d, 'subagent'].filter(Boolean).join(' · ') : d);
  switch (a.kind) {
    case 'prompt':
      return { time, kindLabel: 'prompt', text: `“${oneLine(a.summary)}”`, detail: withSubagent(''), kind: 'prompt', mark, selected, title: a.summary };
    case 'reply':
      return { time, kindLabel: 'said', text: oneLine(a.summary), detail: withSubagent(a.output_tokens ? `${tokens(a.output_tokens)} out` : ''), kind: 'prompt', mark, selected, title: a.summary };
    case 'thought':
      return { time, kindLabel: 'thought', text: oneLine(a.summary), detail: withSubagent(''), kind: 'tool', mark, selected, title: a.summary };
    case 'command': {
      const failed = a.failed || (a.exit_code !== null && a.exit_code !== 0);
      const dur = a.duration_ms > 0 ? duration(a.duration_ms) : '';
      const detail = failed
        ? ['✗', a.exit_code !== null ? `exit ${a.exit_code}` : 'failed', dur && `· ${dur}`].filter(Boolean).join(' ')
        : ['✓', dur].filter(Boolean).join(' ');
      return { time, kindLabel: 'ran', text: oneLine(a.summary), detail: withSubagent(detail), kind: failed ? 'fail' : 'pass', mark, selected, title: a.summary };
    }
    default:
      return { time, kindLabel: a.kind === 'tool' ? a.tool || 'tool' : a.kind, text: oneLine(a.summary || a.path), detail: withSubagent(a.failed ? '✗' : ''), kind: a.failed ? 'fail' : 'tool', mark, selected, title: a.summary };
  }
}

function actionDetail(r: Row): HTMLElement[] {
  const a = r.action!;
  const label = a.kind === 'command' ? 'Command' : a.kind === 'prompt' ? 'Prompt' : a.kind === 'reply' ? 'Assistant' : a.kind === 'thought' ? 'Reasoning' : a.kind === 'tool' ? a.tool || 'Tool call' : a.kind;
  const facts: [string, string][] = [];
  if (a.agent) facts.push(['agent', a.agent]);
  if (a.subagent) facts.push(['subagent', a.subagent]);
  if (a.tool && a.kind !== 'tool') facts.push(['tool', a.tool]);
  if (a.path) facts.push(['path', a.path]);
  if (a.kind === 'command' || a.exit_code !== null) {
    facts.push(['exit', a.exit_code !== null ? String(a.exit_code) : a.failed ? 'failed' : '—']);
  } else if (a.failed) {
    facts.push(['result', 'failed']);
  }
  if (a.duration_ms > 0) facts.push(['duration', duration(a.duration_ms)]);
  const totalTok = (a.input_tokens ?? 0) + (a.output_tokens ?? 0) + (a.cache_read_tokens ?? 0) + (a.cache_write_tokens ?? 0);
  if (totalTok > 0) {
    facts.push(['tokens', `${tokens(a.output_tokens ?? 0)} out · ${tokens(a.input_tokens ?? 0)} in · ${tokens(a.cache_read_tokens ?? 0)} cache`]);
  }
  if (a.cost_usd !== undefined && a.cost_usd !== null) {
    facts.push(['cost', cost(a.cost_usd)]);
  }
  const showOutput = a.output && a.output !== a.summary;
  return [
    h('div', { class: 'detail-head' }, h('span', { class: 'lbl' }, label)),
    h(
      'div',
      { class: 'detail-scroll' },
      h(
        'div',
        { class: 'detail-body' },
        h('pre', null, (a.kind === 'reply' || a.kind === 'thought') && a.output ? a.output : a.summary || '(empty)'),
        showOutput && a.kind !== 'reply' && a.kind !== 'thought'
          ? h(
              'div',
              { class: 'detail-out' },
              h('div', { class: 'lbl' }, a.failed ? 'Error output' : 'Output'),
              h('pre', { class: a.failed ? 'err-out' : undefined }, a.output),
            )
          : null,
        facts.length ? h('dl', null, facts.map(([k, v]) => [h('dt', null, k), h('dd', null, v)])) : null,
      ),
    ),
  ];
}

/** git's status letters as words: A → added. */
function fileStatus(s: string): string {
  return { A: 'added', M: 'modified', D: 'deleted', R: 'renamed', C: 'copied', T: 'type' }[s[0]] ?? s;
}

/** Loop subjects quote commands in backticks for the terminal: `go test`. */
function unquote(s: string): string {
  return s.replace(/^`(.*)`$/, '$1');
}

function deltaText(add: number, del: number): string {
  return add < 0 || del < 0 ? 'binary' : `+${add} −${del}`;
}

function oneLine(s: string): string {
  return s.replace(/\s+/g, ' ').trim();
}
