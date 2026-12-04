import { CopyButton } from './copy-button';

/** Doop component Command: a shell command with a $ prompt and a copy button. */
export function Command({ command }: { command: string }) {
  return (
    <div className="cmd">
      <span className="pr">$</span>
      <code>{command}</code>
      <CopyButton text={command} label="Copy command" />
    </div>
  );
}
