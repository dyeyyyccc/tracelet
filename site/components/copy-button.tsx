'use client';

import { useEffect, useRef, useState } from 'react';

type CopyState = 'idle' | 'copied' | 'failed';

/**
 * Copies text to the clipboard. It only appears once the page knows it has
 * a clipboard, so the static HTML (and a browser without one) shows nothing.
 */
export function CopyButton({ text, label = 'Copy' }: { text: string; label?: string }) {
  const [canCopy, setCanCopy] = useState(false);
  const [state, setState] = useState<CopyState>('idle');
  const timer = useRef<ReturnType<typeof setTimeout>>(undefined);

  useEffect(() => {
    setCanCopy(typeof navigator !== 'undefined' && !!navigator.clipboard);
    return () => clearTimeout(timer.current);
  }, []);

  if (!canCopy) return null;

  async function copy() {
    try {
      await navigator.clipboard.writeText(text);
      setState('copied');
    } catch {
      setState('failed');
    }
    clearTimeout(timer.current);
    timer.current = setTimeout(() => setState('idle'), 1600);
  }

  return (
    <button className="cp" type="button" aria-label={label} data-done={state === 'copied' || undefined} onClick={copy}>
      {state === 'idle' ? 'copy' : state}
    </button>
  );
}
