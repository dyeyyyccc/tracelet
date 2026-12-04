// The command reference, generated from tracelet's own commands:
// content/commands.json is written by `make docs-ref` (cmd/reference.go),
// and a Go test fails when it falls behind the CLI.

import type { Metadata } from 'next';
import GithubSlugger from 'github-slugger';
import { Fragment, type ReactNode } from 'react';
import commands from '@/content/commands.json';
import { CodeBlock, DocsShell } from '@/components/docs';
import { Markdown } from '@/components/markdown';
import { COMMANDS, type TocEntry } from '@/lib/docs';
import { repoUrl } from '@/lib/links';

export const metadata: Metadata = { title: 'Commands · tracelet docs' };

type Flag = { name: string; shorthand?: string; type: string; default?: string; usage: string };
type Command = { path: string; usage: string; short: string; long?: string; example?: string; aliases?: string[]; flags?: Flag[] };

/** `code` spans in help text. */
function inline(text: string): ReactNode {
  return text.split(/(`[^`]+`)/).map((part, i) =>
    part.startsWith('`') && part.endsWith('`') ? <code key={i}>{part.slice(1, -1)}</code> : <Fragment key={i}>{part}</Fragment>,
  );
}

function flagName(f: Flag) {
  const value = f.type === 'bool' ? '' : ` ${f.type}`;
  return `${f.shorthand ? `-${f.shorthand}, ` : ''}--${f.name}${value}`;
}

export default function CommandsPage() {
  const list = commands as Command[];
  const slugger = new GithubSlugger();
  const ids = list.map((c) => slugger.slug(c.path));
  const toc: TocEntry[] = list.map((c, i) => ({ id: ids[i], text: c.path.replace(/^tracelet /, ''), depth: c.path.split(' ').length > 2 ? 3 : 2 }));

  return (
    <DocsShell slug={COMMANDS.slug} title={COMMANDS.title} group={COMMANDS.group} toc={toc} editUrl={`${repoUrl}/tree/main/cmd`} source="Generated from tracelet's commands">
      <p>
        Every command and flag, as <code>tracelet &lt;command&gt; --help</code> prints them. Run <code>tracelet --version</code> to see which
        version you have.
      </p>
      {list.map((c, i) => (
        <section key={c.path} className="cmd-ref">
          <h2 id={ids[i]}>
            <code>{c.path}</code>
          </h2>
          <p className="cmd-short">{inline(c.short)}.</p>
          <CodeBlock lang="bash" label="usage" code={c.usage} />
          {c.long && <Markdown>{c.long}</Markdown>}
          {c.aliases?.length ? (
            <p>
              Also: {c.aliases.map((a, j) => <Fragment key={a}>{j > 0 && ', '}<code>{a}</code></Fragment>)}
            </p>
          ) : null}
          {c.flags?.length ? (
            <div className="table-wrap">
              <table>
                <thead>
                  <tr>
                    <th>Flag</th>
                    <th>Default</th>
                    <th>Meaning</th>
                  </tr>
                </thead>
                <tbody>
                  {c.flags.map((f) => (
                    <tr key={f.name}>
                      <td>
                        <code>{flagName(f)}</code>
                      </td>
                      <td>{f.default ? <code>{f.default}</code> : '—'}</td>
                      <td>{inline(f.usage)}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          ) : null}
          {c.example && <CodeBlock lang="bash" label="examples" code={c.example} />}
        </section>
      ))}
    </DocsShell>
  );
}
