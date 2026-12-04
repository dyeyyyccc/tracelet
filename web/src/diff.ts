// Parses unified diffs from `git diff` into lines with old and new line
// numbers, grouped by file.

export type LineKind = 'ctx' | 'add' | 'del' | 'hunk' | 'note';

export interface DiffLine {
  kind: LineKind;
  /** Line number in the old file; null for added lines and headers. */
  old: number | null;
  /** Line number in the new file; null for deleted lines and headers. */
  new: number | null;
  text: string;
}

export interface FileDiff {
  path: string;
  /** e.g. "new file", "deleted", "renamed from a.go", "binary". */
  note: string;
  insertions: number;
  deletions: number;
  lines: DiffLine[];
}

const hunkRe = /^@@ -(\d+)(?:,\d+)? \+(\d+)(?:,\d+)? @@/;

export function parseDiff(text: string): FileDiff[] {
  const files: FileDiff[] = [];
  let file: FileDiff | null = null;
  let oldNo = 0;
  let newNo = 0;
  let inHunk = false;

  const start = (path: string): FileDiff => {
    const f: FileDiff = { path, note: '', insertions: 0, deletions: 0, lines: [] };
    files.push(f);
    inHunk = false;
    return f;
  };

  const lines = text.split('\n');
  if (lines.at(-1) === '') lines.pop();

  for (const line of lines) {
    if (line.startsWith('diff --git ')) {
      // "diff --git a/x b/x": the b/ side names the file as it is now.
      const m = / b\/(.*)$/.exec(line);
      file = start(m ? m[1] : line.slice(11));
      continue;
    }
    const h = hunkRe.exec(line);
    if (h) {
      file ??= start('');
      oldNo = Number(h[1]);
      newNo = Number(h[2]);
      inHunk = true;
      file.lines.push({ kind: 'hunk', old: null, new: null, text: line });
      continue;
    }
    if (inHunk && file) {
      switch (line[0]) {
        case '+':
          file.lines.push({ kind: 'add', old: null, new: newNo++, text: line.slice(1) });
          file.insertions++;
          break;
        case '-':
          file.lines.push({ kind: 'del', old: oldNo++, new: null, text: line.slice(1) });
          file.deletions++;
          break;
        case '\\':
          file.lines.push({ kind: 'note', old: null, new: null, text: line.slice(2) });
          break;
        default:
          file.lines.push({ kind: 'ctx', old: oldNo++, new: newNo++, text: line.slice(1) });
      }
      continue;
    }
    // Header lines before a file's first hunk.
    if (line.startsWith('--- ')) {
      const path = line.slice(4).replace(/^a\//, '');
      file ??= start(path === '/dev/null' ? '' : path);
    } else if (line.startsWith('+++ ')) {
      const path = line.slice(4).replace(/^b\//, '');
      file ??= start('');
      if (path !== '/dev/null') file.path = path;
    } else if (line.startsWith('Binary file')) {
      // git's "Binary files a/x and b/x differ", or tracelet's "Binary file x changed".
      const m = /^Binary file (.*) changed$/.exec(line);
      file ??= start(m ? m[1] : '');
      file.note = 'binary';
    } else if (file) {
      if (line.startsWith('new file')) file.note = 'new file';
      else if (line.startsWith('deleted file')) file.note = 'deleted';
      else if (line.startsWith('rename from ')) file.note = `renamed from ${line.slice(12)}`;
    }
  }
  return files;
}
