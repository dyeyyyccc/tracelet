'use client';

import { useEffect, useRef, useState } from 'react';

type CopyState = 'idle' | 'copied' | 'failed';

/**
 * Doop component Command: a shell command with a $ prompt and a copy button.
 * The button only appears once the page knows it has a clipboard, so the
 * static HTML (and a browser without one) shows just the selectable command.
 */
export function Command({ command }: { command: string }) {
  const [canCopy, setCanCopy] = useState(false);
  const [state, setState] = useState<CopyState>('idle');
  const timer = useRef<ReturnType<typeof setTimeout>>(undefined);

  useEffect(() => {
    setCanCopy(typeof navigator !== 'undefined' && !!navigator.clipboard);
    return () => clearTimeout(timer.current);
  }, []);

  async function copy() {
    try {
      await navigator.clipboard.writeText(command);
      setState('copied');
    } catch {
      setState('failed');
    }
    clearTimeout(timer.current);
    timer.current = setTimeout(() => setState('idle'), 1600);
  }

  return (
    <div className="cmd">
      <span className="pr">$</span>
      <code>{command}</code>
      {canCopy && (
        <button className="cp" type="button" aria-label="Copy command" data-done={state === 'copied' || undefined} onClick={copy}>
          {state === 'idle' ? 'copy' : state}
        </button>
      )}
    </div>
  );
}
