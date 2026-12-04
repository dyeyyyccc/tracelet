import Link from 'next/link';
import { Children, isValidElement, type ReactNode } from 'react';
import ReactMarkdown, { type Components } from 'react-markdown';
import rehypeSlug from 'rehype-slug';
import remarkGfm from 'remark-gfm';
import { resolveHref } from '@/lib/docs';
import { CodeBlock } from './docs';

const components: Components = {
  a({ href = '', children }) {
    const to = resolveHref(href);
    return to.startsWith('/') ? <Link href={to}>{children}</Link> : <a href={to}>{children}</a>;
  },
  pre({ children }) {
    const code = Children.toArray(children)[0];
    if (!isValidElement<{ className?: string; children?: ReactNode }>(code)) return <pre>{children}</pre>;
    const lang = /language-([\w-]+)/.exec(code.props.className ?? '')?.[1];
    return <CodeBlock lang={lang} code={String(code.props.children ?? '').replace(/\n$/, '')} />;
  },
  // Wide tables scroll on their own instead of the page.
  table({ children }) {
    return (
      <div className="table-wrap">
        <table>{children}</table>
      </div>
    );
  },
};

/** Renders README markdown (GitHub flavoured) with the docs' components. No raw HTML. */
export function Markdown({ children }: { children: string }) {
  return (
    <ReactMarkdown remarkPlugins={[remarkGfm]} rehypePlugins={[rehypeSlug]} components={components}>
      {children}
    </ReactMarkdown>
  );
}
