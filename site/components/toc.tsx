'use client';

import { useEffect, useState } from 'react';
import type { TocEntry } from '@/lib/docs';

/** Doop component TocLink: one heading in "On this page". */
function TocLink({ id, text, depth, active }: { id: string; text: string; depth: 2 | 3; active: boolean }) {
  return (
    <a className="toclink" data-depth={depth} data-active={active} aria-current={active ? 'location' : undefined} href={`#${id}`}>
      {text}
    </a>
  );
}

/** "On this page": the page title and its headings, marking the one being read. */
export function Toc({ title, entries }: { title: string; entries: TocEntry[] }) {
  const [current, setCurrent] = useState('top');

  useEffect(() => {
    if (entries.length === 0) return;
    const onScroll = () => {
      // The last heading that has scrolled past the top third of the screen.
      let id = 'top';
      for (const e of entries) {
        const el = document.getElementById(e.id);
        if (el && el.getBoundingClientRect().top < innerHeight / 3) id = e.id;
      }
      setCurrent(id);
    };
    onScroll();
    addEventListener('scroll', onScroll, { passive: true });
    return () => removeEventListener('scroll', onScroll);
  }, [entries]);

  return (
    <aside className="docs-toc" aria-label="On this page">
      {entries.length > 0 && (
        <>
          <div className="eyebrow">On this page</div>
          <TocLink id="top" text={title} depth={2} active={current === 'top'} />
          {entries.map((e) => (
            <TocLink key={e.id} {...e} active={current === e.id} />
          ))}
        </>
      )}
    </aside>
  );
}
