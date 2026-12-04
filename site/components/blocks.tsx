// The smaller Doop components of the landing page (Button, Step,
// PatternRow) and two page patterns, Fact and Terminal.

import Link from 'next/link';
import type { ReactNode } from 'react';

/** Doop component Button: the page's call to action. */
export function Button({ href, children }: { href: string; children: ReactNode }) {
  // Site paths go through Link, which adds the base path GitHub Pages serves under.
  return href.startsWith('/') ? (
    <Link className="btn" href={href}>
      {children}
    </Link>
  ) : (
    <a className="btn" href={href}>
      {children}
    </a>
  );
}

/** Doop component Step: one numbered step of "How it works". */
export function Step({ num, title, command, children }: { num: string; title: string; command: string; children: ReactNode }) {
  return (
    <div className="step">
      <div className="n">{num}</div>
      <h3>{title}</h3>
      <code>{command}</code>
      <p>{children}</p>
    </div>
  );
}

/** Doop component PatternRow: one loop pattern, what it means, its severity. */
export function PatternRow({ name, severity, children }: { name: string; severity: string; children: ReactNode }) {
  return (
    <div className="pat">
      <span className="name">{name}</span>
      <span className="what">{children}</span>
      <span className="sev">{severity}</span>
    </div>
  );
}

/** One of the "stays on your machine" columns. */
export function Fact({ tag, title, children }: { tag: string; title: string; children: ReactNode }) {
  return (
    <div className="fact">
      <div className="n">{tag}</div>
      <h3>{title}</h3>
      <p>{children}</p>
    </div>
  );
}

/** A file or terminal pane: a labelled bar over preformatted text. */
export function Pane({ label, kind, children }: { label: string; kind: string; children: ReactNode }) {
  return (
    <>
      <div className="bar">
        <span>{label}</span>
        <span>{kind}</span>
      </div>
      <pre>{children}</pre>
    </>
  );
}

export function Terminal({ children }: { children: ReactNode }) {
  return <div className="term">{children}</div>;
}
