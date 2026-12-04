import type { Metadata } from 'next';
import { notFound } from 'next/navigation';
import { DocsShell } from '@/components/docs';
import { Markdown } from '@/components/markdown';
import { docPage, docPages } from '@/lib/docs';
import { readmeUrl } from '@/lib/links';

type Props = { params: Promise<{ slug: string }> };

export const dynamicParams = false;

export function generateStaticParams() {
  return docPages()
    .filter((p) => p.slug)
    .map((p) => ({ slug: p.slug }));
}

export async function generateMetadata({ params }: Props): Promise<Metadata> {
  const page = docPage((await params).slug);
  return { title: page ? `${page.title} · tracelet docs` : 'tracelet docs' };
}

export default async function DocPage({ params }: Props) {
  const page = docPage((await params).slug);
  if (!page) notFound();
  return (
    <DocsShell slug={page.slug} title={page.title} group={page.group} toc={page.toc} editUrl={readmeUrl} source="Built from README.md">
      <Markdown>{page.markdown}</Markdown>
    </DocsShell>
  );
}
