// Types and calls for the JSON API in internal/web. internal/web/api.go
// defines these shapes; change both together.

export interface Session {
  id: number;
  repo: string;
  label: string;
  command: string[];
  started_at: string;
  ended_at: string | null;
  exit_code: number | null;
  /** Still being recorded. Unfinished and not running means it was cut short (e.g. killed). */
  running: boolean;
  /** So far, while running; 0 for a session that never finished. */
  duration_ms: number;
  files_changed: number;
  insertions: number;
  deletions: number;
  cost_usd: number | null;
  /** Possible loops so far; null when the check failed. */
  loops: number | null;
  /** Broken repo rules; null when not checked. */
  rules: number | null;
}

export interface SessionList {
  /** The repo listed; "" when listing every repo. */
  repo: string;
  sessions: Session[];
}

export interface Usage {
  input: number;
  output: number;
  cache_read: number;
  cache_write: number;
}

export interface FileChange {
  path: string;
  status: string;
  /** -1 for binary files. */
  insertions: number;
  deletions: number;
  edits: number;
}

export interface Action {
  seq: number;
  agent: string;
  kind: string;
  tool: string;
  summary: string;
  path: string;
  failed: boolean;
  exit_code: number | null;
  duration_ms: number;
  output?: string;
  subagent?: string;
  input_tokens?: number;
  output_tokens?: number;
  cache_read_tokens?: number;
  cache_write_tokens?: number;
  cost_usd?: number | null;
}

export interface Cause {
  seq: number;
  kind: string;
  tool: string;
  summary: string;
}

export interface Step {
  seq: number;
  path: string;
  insertions: number;
  deletions: number;
  caused_by?: Cause;
}

export interface Turn {
  number: number;
  prompt: string;
  prompt_seq?: number;
  offset_ms: number;
  duration_ms: number;
  replies: string[];
  thoughts: string[];
  files: string[];
  steps: number[];
  commands: number[];
  failed_cmds: number;
  usage?: Usage;
  cost_usd: number | null;
  cost_estimated?: boolean;
}

export type Severity = 'high' | 'medium' | '';

export interface Row {
  offset_ms: number;
  /** created, modified, deleted, or an action kind: prompt, command, edit, read, search, tool. */
  kind: string;
  text: string;
  loop: Severity;
  rule: boolean;
  step?: Step;
  action?: Action;
}

export interface Finding {
  kind: string;
  severity: Severity;
  message: string;
  steps: number[];
  actions: number[];
}

export interface LoopGroup {
  subject: string;
  severity: Severity;
  findings: Finding[];
}

export interface RuleFinding {
  rule: string;
  paths: string[];
  detail: string;
  message: string;
  steps: number[];
}

export interface Detail {
  session: Session;
  agents: string[];
  models: string[];
  usage: Usage | null;
  files: FileChange[];
  timeline: Row[];
  turns: Turn[];
  /** Rows left out of the timeline unless asked for with verbose. */
  hidden: number;
  loops: LoopGroup[];
  loops_error: string;
  loops_incomplete: boolean;
  rules: RuleFinding[];
  rules_error: string;
  rules_from: string;
  /** Built-in and MCP web fetches; omitted when the session made none. */
  web?: { fetches: number; failed: number; domains: string[] };
}

export interface DiffResult {
  diff: string;
  error?: string;
}

export interface Info {
  repo: string;
  version: string;
}

export class ApiError extends Error {}

async function get<T>(path: string): Promise<T> {
  const res = await fetch(path, { headers: { Accept: 'application/json' } });
  const body = await res.json().catch(() => null);
  if (!res.ok) {
    throw new ApiError(body?.error ?? `${res.status} ${res.statusText}`);
  }
  return body as T;
}

export const api = {
  info: () => get<Info>('/api/info'),
  sessions: (all: boolean) => get<SessionList>(`/api/sessions${all ? '?all=1' : ''}`),
  session: (id: number, verbose: boolean) => get<Detail>(`/api/sessions/${id}${verbose ? '?verbose=1' : ''}`),
  stepDiff: (id: number, step: number) => get<DiffResult>(`/api/sessions/${id}/diff?step=${step}`),
  fileDiff: (id: number, path: string) =>
    get<DiffResult>(`/api/sessions/${id}/diff?path=${encodeURIComponent(path)}`),
  fullDiff: (id: number) => get<DiffResult>(`/api/sessions/${id}/diff`),
};
