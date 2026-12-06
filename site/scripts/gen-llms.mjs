// Generates out/llms.txt and out/llms-full.txt from ../README.md and
// content/commands.json so AI agents can read tracelet's docs in one fetch.

import { mkdirSync, readFileSync, writeFileSync } from 'node:fs';
import path from 'node:path';

const siteDir = process.cwd();
const outDir = path.join(siteDir, 'out');
const readme = readFileSync(path.join(siteDir, '..', 'README.md'), 'utf8').trim();
const commands = JSON.parse(readFileSync(path.join(siteDir, 'content', 'commands.json'), 'utf8'));

const siteOrigin = process.env.SITE_ORIGIN ?? 'https://dyeyyyccc.github.io';
const basePath = process.env.BASE_PATH ?? '/tracelet';
const baseUrl = `${siteOrigin.replace(/\/+$/, '')}${basePath.replace(/\/+$/, '')}`;

const pages = [
  { group: 'Getting started', title: 'Introduction', slug: '', note: 'Overview and quick examples' },
  { group: 'Getting started', title: 'Install', slug: 'install', note: 'Homebrew, Go install, release archives' },
  { group: 'Getting started', title: 'Quickstart', slug: 'quickstart', note: 'Record and inspect a first session' },
  { group: 'How-to guides', title: 'Watch GUI and IDE agents', slug: 'watch', note: 'Trace Claude Desktop, Cursor, and Windsurf with tracelet watch' },
  { group: 'How-to guides', title: 'Turns, reasoning, and cost', slug: 'turns', note: 'Turn grouping, assistant replies, causal links, failure snippets, and subagents' },
  { group: 'How-to guides', title: 'Loop detection', slug: 'loop-detection', note: '5 loop patterns, live alerts, and Claude Code hook self-correction' },
  { group: 'How-to guides', title: 'Repo rules', slug: 'repo-rules', note: 'Enforce .tracelet.yml guardrails (paths, lowered, unless_ran)' },
  { group: 'How-to guides', title: 'Interactive TUI', slug: 'tui', note: 'Split-pane live preview, Turns tab, and keyboard navigation' },
  { group: 'How-to guides', title: 'Web UI', slug: 'web-ui', note: 'Local web browser at 127.0.0.1:4317' },
  { group: 'How-to guides', title: 'Transcripts', slug: 'transcripts', note: 'Claude Code, Claude Desktop, subagent files, and $TRACELET_EVENTS schema' },
  { group: 'Explanation', title: 'How it works', slug: 'how-it-works', note: 'Temporary git index snapshots, fsnotify settle window, and timeline limits' },
  { group: 'Reference', title: 'Commands', slug: 'commands', note: 'Generated CLI reference for every tracelet subcommand and flag' },
  { group: 'Reference', title: 'Storage', slug: 'storage', note: 'SQLite database path, migrations, and git snapshot ref cleanup' },
];

const groups = [...new Set(pages.map((p) => p.group))];

const llmsLines = [
  '# tracelet',
  '',
  '> Single-binary local recorder and inspector for coding agents (Claude Code, Claude Desktop, Cursor, Codex, Aider, or any command). Captures before/after git snapshots, live step-by-step file timelines, turns with assistant reasoning and per-turn cost, error outputs, subagents, loop detection, and .tracelet.yml repo rules.',
  '',
  `Full documentation in one file: ${baseUrl}/llms-full.txt`,
  '',
];

for (const g of groups) {
  llmsLines.push(`## ${g}`, '');
  for (const p of pages.filter((x) => x.group === g)) {
    const href = `${baseUrl}/docs/${p.slug ? p.slug + '/' : ''}`;
    llmsLines.push(`- [${p.title}](${href}): ${p.note}`);
  }
  llmsLines.push('');
}

llmsLines.push('## CLI commands', '');
for (const c of commands) {
  llmsLines.push(`- \`${c.usage}\`: ${c.short}`);
}
llmsLines.push('');

const cmdRefLines = ['# CLI command reference', ''];
for (const c of commands) {
  cmdRefLines.push(`## ${c.path}`, '', `Usage: \`${c.usage}\``, '', c.short, '');
  if (c.long) cmdRefLines.push(c.long, '');
  if (c.flags?.length) {
    cmdRefLines.push('Flags:', '');
    for (const f of c.flags) {
      const sh = f.shorthand ? `-${f.shorthand}, ` : '';
      const def = f.default ? ` (default: \`${f.default}\`)` : '';
      cmdRefLines.push(`- \`${sh}--${f.name}\` (${f.type})${def}: ${f.usage}`);
    }
    cmdRefLines.push('');
  }
  if (c.example) {
    cmdRefLines.push('```bash', c.example, '```', '');
  }
}

mkdirSync(outDir, { recursive: true });
writeFileSync(path.join(outDir, 'llms.txt'), llmsLines.join('\n'), 'utf8');
writeFileSync(path.join(outDir, 'llms-full.txt'), `${readme}\n\n---\n\n${cmdRefLines.join('\n')}`, 'utf8');
