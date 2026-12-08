import { Fragment, type ReactNode } from 'react';

/*
 * Tiny Markdown subset for spec descriptions: paragraphs, "- " lists, "#" headings,
 * `code`, **bold** and [links](https://…). Everything is rendered as React text, never as HTML.
 */

function inline(text: string): ReactNode[] {
  const out: ReactNode[] = [];
  const re = /(`[^`]+`|\*\*[^*]+\*\*|\[[^\]]+\]\([^)\s]+\))/g;
  let last = 0;
  let m: RegExpExecArray | null;
  let i = 0;
  while ((m = re.exec(text))) {
    if (m.index > last) out.push(text.slice(last, m.index));
    const tok = m[0];
    if (tok.startsWith('`')) {
      out.push(
        <code key={i++} className="rounded bg-muted px-1 py-0.5 font-mono text-[0.85em]">
          {tok.slice(1, -1)}
        </code>,
      );
    } else if (tok.startsWith('**')) {
      out.push(<strong key={i++}>{tok.slice(2, -2)}</strong>);
    } else {
      const [, label, href] = /^\[([^\]]+)\]\(([^)\s]+)\)$/.exec(tok) ?? [];
      const safe = href && /^(https?:|\/|#)/.test(href);
      out.push(
        safe ? (
          <a key={i++} href={href} className="text-primary hover:underline" target="_blank" rel="noopener noreferrer">
            {label}
          </a>
        ) : (
          <Fragment key={i++}>{label}</Fragment>
        ),
      );
    }
    last = m.index + tok.length;
  }
  if (last < text.length) out.push(text.slice(last));
  return out;
}

export function Markdown({ text, className }: { text: string; className?: string }) {
  const blocks = text.trim().split(/\n\s*\n/);
  return (
    <div className={className}>
      {blocks.map((block, bi) => {
        const lines = block.split('\n');
        if (lines.every((l) => /^\s*[-*] /.test(l) || /^\s{2,}\S/.test(l))) {
          // List; indented continuation lines join the previous item.
          const items: string[] = [];
          for (const l of lines) {
            if (/^\s*[-*] /.test(l)) items.push(l.replace(/^\s*[-*] /, ''));
            else if (items.length) items[items.length - 1] += ` ${l.trim()}`;
          }
          return (
            <ul key={bi} className="my-2 list-disc space-y-1 pl-5">
              {items.map((it, ii) => (
                <li key={ii}>{inline(it)}</li>
              ))}
            </ul>
          );
        }
        const heading = /^(#{1,4})\s+(.*)$/.exec(lines[0]);
        if (heading && lines.length === 1) {
          return (
            <h3 key={bi} className="mt-4 mb-1 font-semibold text-foreground">
              {inline(heading[2])}
            </h3>
          );
        }
        return (
          <p key={bi} className="my-2">
            {inline(lines.join(' '))}
          </p>
        );
      })}
    </div>
  );
}
