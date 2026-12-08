import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { isTransitional } from '@/lib/sessionState';
import { api, unwrap } from './client';
import { qk } from './keys';
import type { CreateSessionRequest, Session } from './types';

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

export function useCreateSession() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (body: CreateSessionRequest) => unwrap(api.POST('/sessions', { body })),
    onSuccess: (s) => {
      qc.setQueryData(qk.session(s.id), s);
      void qc.invalidateQueries({ queryKey: qk.sessions, exact: true });
    },
    meta: { silent: true },
  });
}

export function useDeleteSession() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (id: string) => unwrap(api.DELETE('/sessions/{id}', { params: { path: { id } } })),
    onSuccess: (s) => {
      qc.setQueryData(qk.session(s.id), s);
      qc.setQueryData<Session[]>(qk.sessions, (old) => old?.map((x) => (x.id === s.id ? s : x)));
      void qc.invalidateQueries({ queryKey: qk.sessions, exact: true });
    },
    meta: { silent: true },
  });
}

/** Fetch a fresh one-time URL for the session (valid 60 s, single use). */
export async function connectSession(id: string, signal?: AbortSignal): Promise<string> {
  const res = await unwrap(api.POST('/sessions/{id}/connect', { params: { path: { id } }, signal }));
  return res.url;
}

export function keepaliveSession(id: string): Promise<Session> {
  return unwrap(api.POST('/sessions/{id}/keepalive', { params: { path: { id } } }));
}

export function launchRequest(workspaceId: string): CreateSessionRequest {
  let timezone: string | undefined;
  try {
    timezone = Intl.DateTimeFormat().resolvedOptions().timeZone;
  } catch {
    timezone = undefined;
  }
  return { workspace_id: workspaceId, language: navigator.language, timezone };
}
