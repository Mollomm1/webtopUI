import type { NoHostRejection } from '@/api/types';

/** Why each Docker host refused a session (503 `no_host`). */
export function NoHostRejections({ rejections }: { rejections: NoHostRejection[] | undefined }) {
  if (!rejections?.length) return null;
  return (
    <ul className="mt-2 flex flex-col gap-1 text-sm" data-testid="no-host-rejections">
      {rejections.map((r) => (
        <li key={r.host_id} className="flex flex-wrap gap-x-1.5" data-host-id={r.host_id}>
          <span className="font-medium">{r.name || r.host_id}:</span>
          <span className="text-muted-foreground">{r.reason}</span>
        </li>
      ))}
    </ul>
  );
}
