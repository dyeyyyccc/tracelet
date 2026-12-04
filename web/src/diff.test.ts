import { test } from 'node:test';
import assert from 'node:assert/strict';
import { parseDiff } from './diff.ts';

test('step diff with relabelled header', () => {
  const files = parseDiff(
    '--- a/login.go\n+++ b/login.go\n@@ -3,3 +3,4 @@ func x\n a\n-b\n+c\n+d\n e\n\\ No newline at end of file\n',
  );
  assert.equal(files.length, 1);
  const f = files[0];
  assert.equal(f.path, 'login.go');
  assert.equal(f.insertions, 2);
  assert.equal(f.deletions, 1);
  assert.deepEqual(
    f.lines.map((l) => [l.kind, l.old, l.new, l.text]),
    [
      ['hunk', null, null, '@@ -3,3 +3,4 @@ func x'],
      ['ctx', 3, 3, 'a'],
      ['del', 4, null, 'b'],
      ['add', null, 4, 'c'],
      ['add', null, 5, 'd'],
      ['ctx', 5, 6, 'e'],
      ['note', null, null, 'No newline at end of file'],
    ],
  );
});

test('multi-file git diff with new, deleted and binary files', () => {
  const text = [
    'diff --git a/new.txt b/new.txt',
    'new file mode 100644',
    'index 0000000..e69de29',
    '--- /dev/null',
    '+++ b/new.txt',
    '@@ -0,0 +1 @@',
    '+hello',
    'diff --git a/old.txt b/old.txt',
    'deleted file mode 100644',
    '--- a/old.txt',
    '+++ /dev/null',
    '@@ -1 +0,0 @@',
    '--- looks like a header',
    'diff --git a/img.png b/img.png',
    'Binary files a/img.png and b/img.png differ',
  ].join('\n');
  const files = parseDiff(text);
  assert.deepEqual(
    files.map((f) => [f.path, f.note, f.insertions, f.deletions]),
    [
      ['new.txt', 'new file', 1, 0],
      ['old.txt', 'deleted', 0, 1],
      ['img.png', 'binary', 0, 0],
    ],
  );
  assert.equal(files[1].lines[1].text, '-- looks like a header');
});

test('tracelet binary step', () => {
  const files = parseDiff('Binary file assets/logo.png changed\n');
  assert.deepEqual(files.map((f) => [f.path, f.note]), [['assets/logo.png', 'binary']]);
});

test('empty diff', () => {
  assert.deepEqual(parseDiff(''), []);
});
