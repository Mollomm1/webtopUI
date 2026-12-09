import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { api, unwrap, unwrapVoid } from './client';
import { qk } from './keys';
import type { SiemSink, SiemSinkInput } from './types';

/* Log forwarding (SIEM) sinks. */

const path = (id: string) => ({ params: { path: { id } } });

/** Sinks with their delivery counters, refreshed every 15 s. */
export function useSiemSinks(enabled = true) {
  return useQuery({
    queryKey: qk.admin.siemSinks,
    queryFn: () => unwrap(api.GET('/admin/siem-sinks')),
    enabled,
    refetchInterval: 15_000,
  });
}

function useSinkSideEffects() {
  const qc = useQueryClient();
  return (s?: SiemSink) => {
    if (s) qc.setQueryData<SiemSink[]>(qk.admin.siemSinks, (old) => old?.map((x) => (x.id === s.id ? s : x)));
    void qc.invalidateQueries({ queryKey: qk.admin.siemSinks });
  };
}

export function useCreateSiemSink() {
  const after = useSinkSideEffects();
  return useMutation({
    mutationFn: (body: SiemSinkInput) => unwrap(api.POST('/admin/siem-sinks', { body })),
    onSuccess: after,
    meta: { silent: true },
  });
}

export function useUpdateSiemSink() {
  const after = useSinkSideEffects();
  return useMutation({
    mutationFn: ({ id, body }: { id: string; body: SiemSinkInput }) =>
      unwrap(api.PATCH('/admin/siem-sinks/{id}', { ...path(id), body })),
    onSuccess: after,
    meta: { silent: true },
  });
}

export function useDeleteSiemSink() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (id: string) => unwrapVoid(api.DELETE('/admin/siem-sinks/{id}', path(id))),
    onSuccess: (_d, id) => {
      qc.setQueryData<SiemSink[]>(qk.admin.siemSinks, (old) => old?.filter((x) => x.id !== id));
      void qc.invalidateQueries({ queryKey: qk.admin.siemSinks });
    },
    meta: { silent: true },
  });
}

/** Sends one test event. Errors are toasted; a failed delivery comes back as `ok: false`. */
export function useTestSiemSink() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (id: string) => unwrap(api.POST('/admin/siem-sinks/{id}/test', path(id))),
    onSettled: () => qc.invalidateQueries({ queryKey: qk.admin.siemSinks }),
  });
}
