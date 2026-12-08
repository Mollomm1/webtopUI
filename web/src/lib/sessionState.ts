import type { SessionState } from '@/api/types';

export const TRANSITIONAL_STATES: readonly SessionState[] = [
  'requested',
  'pulling',
  'creating',
  'starting',
  'terminating',
];

export function isTransitional(state: SessionState): boolean {
  return TRANSITIONAL_STATES.includes(state);
}

/** Steps shown in the launch progress dialog, in order. */
export const LAUNCH_STEPS: readonly SessionState[] = ['requested', 'pulling', 'creating', 'starting', 'ready'];

export const STATE_LABELS: Record<SessionState, string> = {
  requested: 'Requested',
  pulling: 'Pulling image',
  creating: 'Creating',
  starting: 'Starting',
  ready: 'Ready',
  terminating: 'Terminating',
  terminated: 'Terminated',
  error: 'Error',
};
