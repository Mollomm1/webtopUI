import { Loader2 } from 'lucide-react';
import type { SessionState } from '@/api/types';
import { Badge, type BadgeVariant } from '@/components/ui/badge';
import { isTransitional, STATE_LABELS } from '@/lib/sessionState';

const VARIANT: Record<SessionState, BadgeVariant> = {
  requested: 'info',
  pulling: 'info',
  creating: 'info',
  starting: 'info',
  ready: 'success',
  stopping: 'warning',
  stopped: 'secondary',
  paused: 'info',
  terminating: 'warning',
  terminated: 'secondary',
  error: 'destructive',
};

export function SessionStateBadge({ state }: { state: SessionState }) {
  return (
    <Badge variant={VARIANT[state] ?? 'secondary'} data-state={state}>
      {isTransitional(state) && <Loader2 className="animate-spin" aria-hidden />}
      {STATE_LABELS[state] ?? state}
    </Badge>
  );
}
