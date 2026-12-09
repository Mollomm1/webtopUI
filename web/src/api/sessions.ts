import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { isTransitional } from '@/lib/sessionState';
import { api, unwrap, unwrapVoid } from './client';
import { qk } from './keys';
import type { CreateSessionRequest, CreateShareRequest, Profile, Session } from './types';

const sessionPath = (id: string) => ({ params: { path: { id } } });

export function useCatalog() {
  return useQuery({
    queryKey: qk.catalog,
    queryFn: () => unwrap(api.GET('/catalog')),
    // Items flip to available once an admin's pull finishes.
    refetchInterval: (q) => (q.state.data?.some((i) => !i.available) ? 10_000 : false),
  });
}

/** The current user's sessions. Polls fast while any session is changing state. */
export function useMySessions() {
  return useQuery({
    queryKey: qk.sessions,
    queryFn: () => unwrap(api.GET('/sessions')),
    refetchInterval: (q) => (q.state.data?.some((s) => isTransitional(s.state)) ? 2_000 : 10_000),
  });
}

/** Sessions other users shared with me. */
export function useSharedSessions() {
  return useQuery({
    queryKey: qk.sharedSessions,
    queryFn: () => unwrap(api.GET('/sessions/shared')),
    refetchInterval: 15_000,
  });
}

function fetchSession(id: string, signal?: AbortSignal) {
  return unwrap(api.GET('/sessions/{id}', { params: { path: { id } }, signal }));
}

export function useSession(
  id: string | undefined,
  options: { refetchInterval: (s: Session | undefined) => number | false },
) {
  return useQuery({
    queryKey: qk.session(id ?? ''),
    queryFn: ({ signal }) => fetchSession(id!, signal),
    enabled: !!id,
    refetchInterval: (q) => options.refetchInterval(q.state.data),
  });
}

/** Writes a changed session into every cache that lists it. */
function useSessionUpdater() {
  const qc = useQueryClient();
  return (s: Session) => {
    qc.setQueryData(qk.session(s.id), s);
    qc.setQueryData<Session[]>(qk.sessions, (old) => old?.map((x) => (x.id === s.id ? s : x)));
    void qc.invalidateQueries({ queryKey: qk.sessions, exact: true });
    void qc.invalidateQueries({ queryKey: qk.admin.sessions });
  };
}

export function useCreateSession() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (body: CreateSessionRequest) => unwrap(api.POST('/sessions', { body })),
    onSuccess: (s) => {
      qc.setQueryData(qk.session(s.id), s);
      void qc.invalidateQueries({ queryKey: qk.sessions, exact: true });
      void qc.invalidateQueries({ queryKey: qk.catalog });
    },
    // A launch refused for a used-up limit means the meter is stale.
    onSettled: () => qc.invalidateQueries({ queryKey: qk.account.usage }),
    meta: { silent: true },
  });
}

export function useDeleteSession() {
  const update = useSessionUpdater();
  return useMutation({
    mutationFn: (id: string) => unwrap(api.DELETE('/sessions/{id}', sessionPath(id))),
    onSuccess: update,
    meta: { silent: true },
  });
}

export type SessionAction = 'stop' | 'start' | 'pause' | 'resume';

function runAction(id: string, action: SessionAction): Promise<Session> {
  switch (action) {
    case 'stop':
      return unwrap(api.POST('/sessions/{id}/stop', sessionPath(id)));
    case 'start':
      return unwrap(api.POST('/sessions/{id}/start', sessionPath(id)));
    case 'pause':
      return unwrap(api.POST('/sessions/{id}/pause', sessionPath(id)));
    case 'resume':
      return unwrap(api.POST('/sessions/{id}/resume', sessionPath(id)));
  }
}

/** Stop / start / pause / resume. Errors are toasted. */
export function useSessionAction() {
  const update = useSessionUpdater();
  return useMutation({
    mutationFn: ({ id, action }: { id: string; action: SessionAction }) => runAction(id, action),
    onSuccess: update,
  });
}

/** Fetch a fresh one-time URL for the session (valid 60 s, single use). */
export async function connectSession(id: string, signal?: AbortSignal): Promise<string> {
  const res = await unwrap(api.POST('/sessions/{id}/connect', { params: { path: { id } }, signal }));
  return res.url;
}

export function keepaliveSession(id: string): Promise<Session> {
  return unwrap(api.POST('/sessions/{id}/keepalive', sessionPath(id)));
}

export interface LaunchExtras {
  launch_values?: Record<string, string>;
  network?: string;
  persistent_profile?: boolean;
  egress_gateway_id?: string;
  /** One of GET /zones; left out: the scheduler picks. */
  zone_id?: string;
}

export function launchRequest(workspaceId: string, extras: LaunchExtras = {}): CreateSessionRequest {
  let timezone: string | undefined;
  try {
    timezone = Intl.DateTimeFormat().resolvedOptions().timeZone;
  } catch {
    timezone = undefined;
  }
  return { workspace_id: workspaceId, language: navigator.language, timezone, ...extras };
}

/* ---------- Shares ---------- */

export function useSessionShares(id: string, enabled = true) {
  return useQuery({
    queryKey: qk.sessionShares(id),
    queryFn: () => unwrap(api.GET('/sessions/{id}/shares', sessionPath(id))),
    enabled,
  });
}

function useShareSideEffects() {
  const qc = useQueryClient();
  return (sessionId: string) => {
    void qc.invalidateQueries({ queryKey: qk.sessionShares(sessionId) });
    void qc.invalidateQueries({ queryKey: qk.session(sessionId), exact: true });
    void qc.invalidateQueries({ queryKey: qk.sessions, exact: true });
    void qc.invalidateQueries({ queryKey: qk.admin.sessionDetail(sessionId) });
  };
}

export function useCreateShare() {
  const after = useShareSideEffects();
  return useMutation({
    mutationFn: ({ sessionId, body }: { sessionId: string; body: CreateShareRequest }) =>
      unwrap(api.POST('/sessions/{id}/shares', { ...sessionPath(sessionId), body })),
    onSuccess: (_r, { sessionId }) => after(sessionId),
    meta: { silent: true },
  });
}

export function useRevokeShare() {
  const after = useShareSideEffects();
  return useMutation({
    mutationFn: ({ sessionId, shareId }: { sessionId: string; shareId: string }) =>
      unwrapVoid(
        api.DELETE('/sessions/{id}/shares/{share_id}', { params: { path: { id: sessionId, share_id: shareId } } }),
      ),
    onSuccess: (_r, { sessionId }) => after(sessionId),
  });
}

export function redeemShare(token: string, signal?: AbortSignal) {
  return unwrap(api.POST('/shares/redeem', { body: { token }, signal }));
}

/* ---------- Profiles ---------- */

export function useProfiles() {
  return useQuery({ queryKey: qk.profiles, queryFn: () => unwrap(api.GET('/profiles')) });
}

export function useDeleteProfile() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (workspaceId: string) =>
      unwrapVoid(api.DELETE('/profiles/{workspace_id}', { params: { path: { workspace_id: workspaceId } } })),
    onSuccess: (_r, workspaceId) => {
      qc.setQueryData<Profile[]>(qk.profiles, (old) => old?.filter((p) => p.workspace_id !== workspaceId));
      void qc.invalidateQueries({ queryKey: qk.profiles });
      void qc.invalidateQueries({ queryKey: qk.catalog });
    },
    meta: { silent: true },
  });
}
