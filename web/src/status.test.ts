import { test } from 'node:test';
import assert from 'node:assert/strict';
import type { Session } from './api.ts';
import { exitText, sessionDuration, status } from './views/sessions.ts';

const base: Session = {
  id: 1, repo: '/r', label: '', command: ['agent'], started_at: '2026-01-01T00:00:00Z',
  ended_at: null, exit_code: null, running: false, duration_ms: 0,
  files_changed: 0, insertions: 0, deletions: 0, cost_usd: null, loops: null, rules: null,
};

test('a session still being recorded', () => {
  const s = { ...base, running: true, duration_ms: 65_000 };
  assert.equal(status(s), 'running');
  assert.equal(exitText(s), 'recording');
  assert.notEqual(sessionDuration(s), '—');
});

test('a session whose recorder was killed', () => {
  assert.equal(status(base), 'unfinished');
  assert.equal(exitText(base), 'unfinished');
  assert.equal(sessionDuration(base), '—');
});

test('finished sessions', () => {
  const ok = { ...base, ended_at: '2026-01-01T00:01:00Z', exit_code: 0, duration_ms: 60_000 };
  assert.equal(status(ok), 'pass');
  assert.equal(exitText(ok), 'exit 0');
  assert.equal(status({ ...ok, exit_code: 2 }), 'fail');
  assert.equal(exitText({ ...ok, exit_code: 2 }), 'exit 2');
});
