// Text formatting, matching internal/format so the CLI, TUI and web UI read
// the same.

/** 850ms, 3.2s, 4m05s, 1h12m. Zero or less is "-". */
export function duration(ms: number): string {
  if (ms <= 0) return '-';
  if (ms < 1000) return `${Math.round(ms)}ms`;
  const s = ms / 1000;
  if (s < 60) return `${s.toFixed(1)}s`;
  if (s < 3600) return `${Math.floor(s / 60)}m${pad2(Math.floor(s) % 60)}s`;
  return `${Math.floor(s / 3600)}h${pad2(Math.floor(s / 60) % 60)}m`;
}

/** Time since the session started: +4.2s under a minute, else +m:ss or +h:mm:ss. */
export function offset(ms: number, totalMs: number): string {
  ms = Math.max(0, ms);
  const s = ms / 1000;
  if (totalMs < 60_000) return `+${s.toFixed(1)}s`;
  if (s < 3600) return `+${Math.floor(s / 60)}:${pad2(Math.floor(s) % 60)}`;
  return `+${Math.floor(s / 3600)}:${pad2(Math.floor(s / 60) % 60)}:${pad2(Math.floor(s) % 60)}`;
}

/** $0.42, <$0.01. */
export function cost(usd: number): string {
  if (usd > 0 && usd < 0.01) return '<$0.01';
  return `$${usd.toFixed(2)}`;
}

/** 950, 12.3k, 4.1M. */
export function tokens(n: number): string {
  if (n >= 1_000_000) return `${(n / 1e6).toFixed(1)}M`;
  if (n >= 1_000) return `${(n / 1e3).toFixed(1)}k`;
  return String(n);
}

export function plural(n: number, one: string, many: string): string {
  return n === 1 ? one : many;
}

/** 1,204 */
export function count(n: number): string {
  return n.toLocaleString('en-US');
}

const weekday = new Intl.DateTimeFormat('en-US', { weekday: 'short' });
const monthDay = new Intl.DateTimeFormat('en-US', { month: 'short', day: 'numeric' });

/** When a session started, for the list: "today 14:02", "yesterday 18:20", "Mon 11:47", "Nov 3 09:15". */
export function when(iso: string, now = new Date()): string {
  const t = new Date(iso);
  const hm = `${pad2(t.getHours())}:${pad2(t.getMinutes())}`;
  const day = (d: Date) => new Date(d.getFullYear(), d.getMonth(), d.getDate()).getTime();
  const days = Math.round((day(now) - day(t)) / 86_400_000);
  if (days <= 0) return `today ${hm}`;
  if (days === 1) return `yesterday ${hm}`;
  if (days < 7) return `${weekday.format(t)} ${hm}`;
  return `${monthDay.format(t)} ${hm}`;
}

function pad2(n: number): string {
  return String(n).padStart(2, '0');
}
