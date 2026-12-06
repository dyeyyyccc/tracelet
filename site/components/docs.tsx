// The docs page: Doop canvas "tracelet view — web UI", page "Docs".
// SideLink, SideGroup, CodeBlock, TocLink and Pager are its components.

import Link from 'next/link';
import type { ReactNode } from 'react';
import { readingOrder, sidebar, type TocEntry } from '@/lib/docs';
import { CopyButton } from './copy-button';
import { SiteNav } from './site-nav';
import { Toc } from './toc';

const docHref = (slug: string) => `/docs/${slug ? slug + '/' : ''}`;

export function SideLink({ slug, title, active }: { slug: string; title: string; active: boolean }) {
  return (
    <Link className="slink" data-active={active} aria-current={active ? 'page' : undefined} href={docHref(slug)}>
      {title}
    </Link>
  );
}

export function SideGroup({ title, children }: { title: string; children: ReactNode }) {
  return (
    <div className="sgroup">
      <div className="sg-title">{title}</div>
      <div className="sg-items">{children}</div>
    </div>
  );
}

const kinds: Record<string, string> = { bash: 'shell', sh: 'shell', shell: 'shell', yaml: 'yaml', yml: 'yaml', json: 'json', go: 'go', ts: 'typescript' };

/** A code block: the language over the code, with a copy button. */
export function CodeBlock({ code, lang, label }: { code: string; lang?: string; label?: string }) {
  // Output wraps; commands and config scroll instead, since a wrapped line
  // would read as two.
  return (
    <div className="codeblock" data-wrap={!lang}>
      <div className="cb-bar">
        <span>{label ?? (lang ? (kinds[lang] ?? lang) : code.startsWith('$ ') ? 'terminal' : 'text')}</span>
        <CopyButton text={code} label="Copy code" />
      </div>
      <pre className="cb-pre">
        <code>{code}</code>
      </pre>
    </div>
  );
}

export function Pager({ slug, title, dir }: { slug: string; title: string; dir: 'prev' | 'next' }) {
  return (
    <Link className="pager" data-dir={dir} href={docHref(slug)}>
      <span className="pg-dir">{dir === 'prev' ? 'Previous' : 'Next'}</span>
      <span className="pg-title">{dir === 'prev' ? `← ${title}` : `${title} →`}</span>
    </Link>
  );
}

type ShellProps = {
  slug: string;
  title: string;
  group: string;
  toc: TocEntry[];
  editUrl: string;
  source: string;
  children: ReactNode;
};

/** A docs page: site nav, sidebar, the content, and its table of contents. */
export function DocsShell({ slug, title, group, toc, editUrl, source, children }: ShellProps) {
  const order = readingOrder();
  const i = order.findIndex((p) => p.slug === slug);
  const prev = order[i - 1];
  const next = order[i + 1];
  const nav = sidebar().map((g) => (
    <SideGroup key={g.group} title={g.group}>
      {g.items.map((p) => (
        <SideLink key={p.slug} slug={p.slug} title={p.title} active={p.slug === slug} />
      ))}
    </SideGroup>
  ));

  return (
    <>
      <SiteNav current="docs" />
      <div className="docs-page" data-toc={toc.length > 0}>
        <aside className="docs-side" aria-label="Docs">
          {nav}
        </aside>
        <details className="docs-menu">
          <summary>
            <span className="eyebrow">Docs</span> {title}
          </summary>
          <div className="docs-menu-items">{nav}</div>
        </details>
        <main className="docs-main">
          <div className="eyebrow" data-group={group}>
            {group}
          </div>
          <h1 className="docs-title">{title}</h1>
          <div className="prose">{children}</div>
          <div className="docs-foot">
            <span>{source}</span>
            <span>
              <a href={`${process.env.BASE_PATH ?? ''}/llms.txt`}>llms.txt</a> · <a href={editUrl}>Edit on GitHub ↗</a>
            </span>
          </div>
          <nav className="pagers" aria-label="Previous and next page">
            {prev ? <Pager slug={prev.slug} title={prev.title} dir="prev" /> : <span />}
            {next ? <Pager slug={next.slug} title={next.title} dir="next" /> : <span />}
          </nav>
        </main>
        {toc.length > 0 && <Toc title={title} entries={toc} />}
      </div>
    </>
  );
}
