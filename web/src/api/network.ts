import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { api, unwrap, unwrapVoid } from './client';
import { qk } from './keys';
import type {
  EgressGateway,
  EgressGatewayInput,
  WebCategoryImportRequest,
  WebCategoryInput,
  WebCategoryList,
  WebFilterPolicy,
  WebFilterPolicyInput,
} from './types';

/* Web filter policies, web categories and egress gateways. */

const path = (id: string) => ({ params: { path: { id } } });

/** The HTTPS inspection CA certificate (PEM). Cookie auth works for a plain link. */
export const EGRESS_CA_URL = '/api/v1/admin/egress/ca.crt';

/* ---------- Web filter policies ---------- */

export function useWebFilters(enabled = true) {
  return useQuery({ queryKey: qk.admin.webFilters, queryFn: () => unwrap(api.GET('/admin/web-filters')), enabled });
}

export function useWebFilter(id: string | undefined) {
  return useQuery({
    queryKey: qk.admin.webFilter(id ?? ''),
    queryFn: () => unwrap(api.GET('/admin/web-filters/{id}', path(id!))),
    enabled: !!id,
  });
}

function useWebFilterSideEffects() {
  const qc = useQueryClient();
  return (f?: WebFilterPolicy) => {
    if (f) {
      qc.setQueryData(qk.admin.webFilter(f.id), f);
      qc.setQueryData<WebFilterPolicy[]>(qk.admin.webFilters, (old) => old?.map((x) => (x.id === f.id ? f : x)));
    }
    void qc.invalidateQueries({ queryKey: qk.admin.webFilters });
  };
}

export function useCreateWebFilter() {
  const after = useWebFilterSideEffects();
  return useMutation({
    mutationFn: (body: WebFilterPolicyInput) => unwrap(api.POST('/admin/web-filters', { body })),
    onSuccess: after,
    meta: { silent: true },
  });
}

export function useUpdateWebFilter() {
  const after = useWebFilterSideEffects();
  return useMutation({
    mutationFn: ({ id, body }: { id: string; body: WebFilterPolicyInput }) =>
      unwrap(api.PATCH('/admin/web-filters/{id}', { ...path(id), body })),
    onSuccess: after,
    meta: { silent: true },
  });
}

export function useDeleteWebFilter() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (id: string) => unwrapVoid(api.DELETE('/admin/web-filters/{id}', path(id))),
    onSuccess: (_d, id) => {
      qc.setQueryData<WebFilterPolicy[]>(qk.admin.webFilters, (old) => old?.filter((x) => x.id !== id));
      qc.removeQueries({ queryKey: qk.admin.webFilter(id), exact: true });
      void qc.invalidateQueries({ queryKey: qk.admin.webFilters });
    },
    meta: { silent: true },
  });
}

export function useTestWebFilter() {
  return useMutation({
    mutationFn: ({ id, url }: { id: string; url: string }) =>
      unwrap(api.POST('/admin/web-filters/{id}/test', { ...path(id), body: { url } })),
    meta: { silent: true },
  });
}

/* ---------- Web categories ---------- */

/** Categories and the list import. Polls every 2 s while an import runs. */
export function useWebCategories(enabled = true) {
  return useQuery({
    queryKey: qk.admin.webCategories,
    queryFn: () => unwrap(api.GET('/admin/web-categories')),
    enabled,
    refetchInterval: (q) => (q.state.data?.import.state === 'running' ? 2_000 : false),
  });
}

export function useWebCategory(name: string | undefined, q: string, limit = 200) {
  return useQuery({
    queryKey: qk.admin.webCategory(name ?? '', q, limit),
    queryFn: () =>
      unwrap(
        api.GET('/admin/web-categories/{name}', {
          params: { path: { name: name! }, query: { q: q || undefined, limit } },
        }),
      ),
    enabled: !!name,
  });
}

export function useImportWebCategories() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (body: WebCategoryImportRequest) => unwrap(api.POST('/admin/web-categories/import', { body })),
    onSuccess: (imp) => {
      qc.setQueryData<WebCategoryList>(qk.admin.webCategories, (old) => (old ? { ...old, import: imp } : old));
      void qc.invalidateQueries({ queryKey: qk.admin.webCategories, exact: true });
    },
    meta: { silent: true },
  });
}

export function usePutWebCategory() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: ({ name, body }: { name: string; body: WebCategoryInput }) =>
      unwrap(api.PUT('/admin/web-categories/{name}', { params: { path: { name } }, body })),
    onSuccess: () => qc.invalidateQueries({ queryKey: qk.admin.webCategories }),
    meta: { silent: true },
  });
}

export function useDeleteWebCategory() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (name: string) => unwrapVoid(api.DELETE('/admin/web-categories/{name}', { params: { path: { name } } })),
    onSuccess: () => qc.invalidateQueries({ queryKey: qk.admin.webCategories }),
    meta: { silent: true },
  });
}

/* ---------- Egress gateways ---------- */

const isSettling = (g: EgressGateway) => g.status === 'starting' || (g.enabled && g.status === 'unknown');

/** Gateways with their status. With `poll`, refreshes while one is starting (and every 30 s otherwise). */
export function useEgressGateways(options: { enabled?: boolean; poll?: boolean } = {}) {
  return useQuery({
    queryKey: qk.admin.egressGateways,
    queryFn: () => unwrap(api.GET('/admin/egress-gateways')),
    enabled: options.enabled ?? true,
    refetchInterval: (q) => (!options.poll ? false : q.state.data?.some(isSettling) ? 3_000 : 30_000),
  });
}

export function useEgressGateway(id: string | undefined) {
  return useQuery({
    queryKey: qk.admin.egressGateway(id ?? ''),
    queryFn: () => unwrap(api.GET('/admin/egress-gateways/{id}', path(id!))),
    enabled: !!id,
    refetchInterval: (q) => (q.state.data && isSettling(q.state.data) ? 3_000 : false),
  });
}

function useGatewaySideEffects() {
  const qc = useQueryClient();
  return (g?: EgressGateway) => {
    if (g) {
      qc.setQueryData(qk.admin.egressGateway(g.id), g);
      qc.setQueryData<EgressGateway[]>(qk.admin.egressGateways, (old) => old?.map((x) => (x.id === g.id ? g : x)));
    }
    void qc.invalidateQueries({ queryKey: qk.admin.egressGateways });
    // Launch choices depend on gateways.
    void qc.invalidateQueries({ queryKey: qk.catalog });
  };
}

export function useCreateEgressGateway() {
  const after = useGatewaySideEffects();
  return useMutation({
    mutationFn: (body: EgressGatewayInput) => unwrap(api.POST('/admin/egress-gateways', { body })),
    onSuccess: after,
    meta: { silent: true },
  });
}

export function useUpdateEgressGateway() {
  const after = useGatewaySideEffects();
  return useMutation({
    mutationFn: ({ id, body }: { id: string; body: EgressGatewayInput }) =>
      unwrap(api.PATCH('/admin/egress-gateways/{id}', { ...path(id), body })),
    onSuccess: after,
    meta: { silent: true },
  });
}

export function useDeleteEgressGateway() {
  const qc = useQueryClient();
  const after = useGatewaySideEffects();
  return useMutation({
    mutationFn: (id: string) => unwrapVoid(api.DELETE('/admin/egress-gateways/{id}', path(id))),
    onSuccess: (_d, id) => {
      qc.setQueryData<EgressGateway[]>(qk.admin.egressGateways, (old) => old?.filter((x) => x.id !== id));
      qc.removeQueries({ queryKey: qk.admin.egressGateway(id), exact: true });
      after();
    },
    meta: { silent: true },
  });
}

/** Check now. Errors are toasted. */
export function useCheckEgressGateway() {
  const after = useGatewaySideEffects();
  return useMutation({
    mutationFn: (id: string) => unwrap(api.POST('/admin/egress-gateways/{id}/check', path(id))),
    onSuccess: after,
  });
}

/** Recreate a gluetun container. */
export function useRestartEgressGateway() {
  const after = useGatewaySideEffects();
  return useMutation({
    mutationFn: (id: string) => unwrap(api.POST('/admin/egress-gateways/{id}/restart', path(id))),
    onSuccess: after,
    meta: { silent: true },
  });
}
