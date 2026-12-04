import type { Metadata } from 'next';
import { DocsShell } from '@/components/docs';
import { Markdown } from '@/components/markdown';
import { docPage } from '@/lib/docs';
import { readmeUrl } from '@/lib/links';

export const metadata: Metadata = { title: 'tracelet docs' };

export default function DocsIndex() {
  const page = docPage('')!;
  return (
    <DocsShell slug="" title={page.title} group={page.group} toc={page.toc} editUrl={readmeUrl} source="Built from README.md">
      <Markdown>{page.markdown}</Markdown>
    </DocsShell>
  );
}
