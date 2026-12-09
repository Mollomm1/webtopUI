import { isApiError } from '@/api/errors';

/** Lines of a textarea → trimmed, non-empty, de-duplicated entries. */
export function parseLines(text: string): string[] {
  const seen = new Set<string>();
  const out: string[] = [];
  for (const raw of text.split(/[\n,]/)) {
    const v = raw.trim();
    if (v && !seen.has(v.toLowerCase())) {
      seen.add(v.toLowerCase());
      out.push(v);
    }
  }
  return out;
}

export const joinLines = (list: string[] | null | undefined) => (list ?? []).join('\n');

/** Deleting something still referenced answers 409 in_use; add what to do about it. */
export async function explainInUse(run: () => Promise<unknown>, hint: string): Promise<void> {
  try {
    await run();
  } catch (err) {
    if (isApiError(err, 409, 'in_use')) throw new Error(`${err.message} ${hint}`, { cause: err });
    throw err;
  }
}

export const plural = (n: number, one: string, many = `${one}s`) => `${n.toLocaleString()} ${n === 1 ? one : many}`;
