// The docs pages are the README, split at its "## " headings at build time,
// so the website and the README can't disagree. NAV below decides each
// section's page, sidebar group and order. A README section NAV doesn't
// know still gets a page, under "More", so nothing in the README is ever
// missing from the website.

import { readFileSync } from 'node:fs';
import path from 'node:path';
import GithubSlugger from 'github-slugger';
import { repoUrl } from './links';

export type DocPage = {
  slug: string; // '' for the introduction, at /docs/
  title: string;
  group: string;
  markdown: string; // with headings moved up a level: the page title is the h1
  toc: TocEntry[];
};

export type TocEntry = { id: string; text: string; depth: 2 | 3 };

type NavEntry = { heading: string; slug: string; group: string; title?: string };

/** The README's "## " headings, organized by Diataxis (Getting started → How-to → Explanation → Reference). */
const NAV: NavEntry[] = [
  { heading: '', slug: '', group: 'Getting started', title: 'Introduction' },
  { heading: 'Install', slug: 'install', group: 'Getting started' },
  { heading: 'Quickstart', slug: 'quickstart', group: 'Getting started' },
  { heading: 'Watch GUI and IDE agents', slug: 'watch', group: 'How-to guides' },
  { heading: 'Turns, reasoning, and cost', slug: 'turns', group: 'How-to guides' },
  { heading: 'Loop detection', slug: 'loop-detection', group: 'How-to guides' },
  { heading: 'Repo rules', slug: 'repo-rules', group: 'How-to guides' },
  { heading: 'Interactive TUI', slug: 'tui', group: 'How-to guides' },
  { heading: 'Web UI', slug: 'web-ui', group: 'How-to guides' },
  { heading: 'Pull request summaries', slug: 'pr-summaries', group: 'How-to guides' },
  { heading: 'Transcripts', slug: 'transcripts', group: 'How-to guides' },
  { heading: 'How it works', slug: 'how-it-works', group: 'Explanation' },
  { heading: 'Storage', slug: 'storage', group: 'Reference' },
  { heading: 'Roadmap', slug: 'roadmap', group: 'Project' },
  { heading: 'Development', slug: 'development', group: 'Project' },
];

/** README sections that are not pages: the site's footer links the license. */
const SKIP = new Set(['License']);

/** Pages that are not README sections. */
export const COMMANDS = { slug: 'commands', title: 'Commands', group: 'Reference' } as const;

export const GROUPS = ['Getting started', 'How-to guides', 'Explanation', 'Reference', 'Project', 'More'];

type Section = { heading: string; body: string };

/** Splits the README at "## " headings, ignoring "#" lines inside code fences. */
function sections(readme: string): Section[] {
  const out: Section[] = [{ heading: '', body: '' }];
  let fence = '';
  for (const line of readme.split('\n')) {
    const f = /^(```+|~~~+)/.exec(line);
    if (f) fence = fence ? (line.startsWith(fence) ? '' : fence) : f[1];
    const h = !fence && /^## (.+?)\s*#*\s*$/.exec(line);
    if (h) out.push({ heading: h[1], body: '' });
    else out[out.length - 1].body += line + '\n';
  }
  return out;
}

/** Calls fn on each line outside code fences; fn returns the replacement. */
function mapProse(md: string, fn: (line: string) => string): string {
  let fence = '';
  return md
    .split('\n')
    .map((line) => {
      const f = /^(```+|~~~+)/.exec(line);
      if (f) {
        fence = fence ? (line.startsWith(fence) ? '' : fence) : f[1];
        return line;
      }
      return fence ? line : fn(line);
    })
    .join('\n');
}

const headingRe = /^(#{2,6}) (.+?)\s*#*\s*$/;

/** Plain text of a heading's markdown, as GitHub slugs it. */
function headingText(md: string): string {
  return md.replace(/`([^`]*)`/g, '$1').replace(/\[([^\]]*)\]\([^)]*\)/g, '$1').replace(/[*_]/g, '');
}

let cache: { pages: DocPage[]; anchors: Map<string, string> } | null = null;

function load() {
  if (cache) return cache;
  // Next builds from site/; the README is the repo's.
  const readme = readFileSync(path.join(process.cwd(), '..', 'README.md'), 'utf8');
  const all = sections(readme);

  // Where every README anchor lives now, slugged across the whole file the
  // way GitHub does, so a link like (#repo-rules) finds its page.
  const anchors = new Map<string, string>();
  const readmeSlugs = new GithubSlugger();

  const pages: DocPage[] = [];
  for (const s of all) {
    if (SKIP.has(s.heading)) continue;
    const nav = NAV.find((n) => n.heading === s.heading);
    const slug = nav?.slug ?? new GithubSlugger().slug(s.heading);
    const page = `/docs/${slug ? slug + '/' : ''}`;
    if (s.heading) anchors.set(readmeSlugs.slug(headingText(s.heading)), page);

    let body = s.body;
    if (!s.heading) {
      // The introduction: drop the "# tracelet" title and the website link.
      body = body.replace(/^# .*\n/, '').replace(/^\*\*Website:\*\*.*\n/m, '');
    }

    // Move headings up a level (### becomes ##) and collect the page's
    // table of contents, slugged per page as rehype-slug will.
    const pageSlugs = new GithubSlugger();
    const toc: TocEntry[] = [];
    body = mapProse(body, (line) => {
      const h = headingRe.exec(line);
      if (!h) return line;
      const depth = h[1].length - 1;
      const text = headingText(h[2]);
      const id = pageSlugs.slug(text);
      anchors.set(readmeSlugs.slug(text), `${page}#${id}`);
      if (depth <= 3) toc.push({ id, text, depth: depth as 2 | 3 });
      return `${'#'.repeat(depth)} ${h[2]}`;
    });

    pages.push({ slug, title: nav?.title ?? s.heading, group: nav?.group ?? 'More', markdown: body.trim() + '\n', toc });
  }

  const order = (p: DocPage) => {
    const i = NAV.findIndex((n) => n.slug === p.slug);
    return i < 0 ? NAV.length : i;
  };
  pages.sort((a, b) => order(a) - order(b));
  cache = { pages, anchors };
  return cache;
}

export function docPages(): DocPage[] {
  return load().pages;
}

export function docPage(slug: string): DocPage | undefined {
  return load().pages.find((p) => p.slug === slug);
}

/**
 * Where a README link points on the website: README anchors go to the page
 * that now holds them, repo files go to GitHub, everything else is left alone.
 */
export function resolveHref(href: string): string {
  if (href.startsWith('#')) return load().anchors.get(href.slice(1)) ?? href;
  if (/^[a-z][a-z0-9+.-]*:/i.test(href) || href.startsWith('/')) return href;
  return `${repoUrl}/blob/main/${href.replace(/^\.\//, '')}`;
}

/** The sidebar: groups in order, each with its pages. */
export function sidebar(): { group: string; items: { slug: string; title: string }[] }[] {
  const items = [...load().pages.map((p) => ({ slug: p.slug, title: p.title, group: p.group }))];
  // Commands goes first in Reference.
  const at = items.findIndex((i) => i.group === COMMANDS.group);
  items.splice(at < 0 ? items.length : at, 0, { ...COMMANDS });
  return GROUPS.map((group) => ({ group, items: items.filter((i) => i.group === group) })).filter((g) => g.items.length > 0);
}

/** Pages in reading order, for previous / next links. */
export function readingOrder(): { slug: string; title: string }[] {
  return sidebar().flatMap((g) => g.items);
}
