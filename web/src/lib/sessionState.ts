import type { SessionState } from '@/api/types';

export const TRANSITIONAL_STATES: readonly SessionState[] = [
  'requested',
  'pulling',
  'creating',
  'starting',
  'stopping',
  'terminating',
];

export function isTransitional(state: SessionState): boolean {
  return TRANSITIONAL_STATES.includes(state);
}

/** The session is gone or going (no further actions). */
export function isEnding(state: SessionState): boolean {
  return state === 'terminating' || state === 'terminated';
}

/** Steps shown in the launch progress dialog, in order. */
export const LAUNCH_STEPS: readonly SessionState[] = ['requested', 'pulling', 'creating', 'starting', 'ready'];

export const STATE_LABELS: Record<SessionState, string> = {
  requested: 'Requested',
  pulling: 'Pulling image',
  creating: 'Creating',
  starting: 'Starting',
  ready: 'Ready',
  stopping: 'Stopping',
  stopped: 'Stopped',
  paused: 'Paused',
  terminating: 'Terminating',
  terminated: 'Terminated',
  error: 'Error',
};
