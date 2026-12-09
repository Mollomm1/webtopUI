import { keepPreviousData, useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { api, unwrap, unwrapVoid } from './client';
import { qk, type RecordingFilters } from './keys';
import type { RecordingStorage, RecordingStorageInput } from './types';

/* Session recordings and where they are stored. */

const path = (id: string) => ({ params: { path: { id } } });

export function useRecordings(filters: RecordingFilters, enabled = true) {
  return useQuery({
    queryKey: qk.admin.recordingList(filters),
    queryFn: () =>
      unwrap(
        api.GET('/admin/recordings', {
          params: {
            query: {
              limit: filters.limit,
              offset: filters.offset,
              q: filters.q || undefined,
              user_id: filters.user_id || undefined,
              session_id: filters.session_id || undefined,
              status: filters.status || undefined,
              from: filters.from || undefined,
              to: filters.to || undefined,
            },
          },
        }),
      ),
    placeholderData: keepPreviousData,
    enabled,
    // Recordings in progress grow and finish on their own.
    refetchInterval: (q) =>
      q.state.data?.items.some((r) => r.status === 'recording' || r.status === 'processing') ? 10_000 : false,
  });
}

export function useRecording(id: string | undefined) {
  return useQuery({
    queryKey: qk.admin.recording(id ?? ''),
    queryFn: () => unwrap(api.GET('/admin/recordings/{id}', path(id!))),
    enabled: !!id,
    refetchInterval: (q) =>
      q.state.data?.status === 'recording' || q.state.data?.status === 'processing' ? 10_000 : false,
  });
}

export function useDeleteRecording() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (id: string) => unwrapVoid(api.DELETE('/admin/recordings/{id}', path(id))),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: qk.admin.recordings });
      void qc.invalidateQueries({ queryKey: qk.admin.sessions });
    },
    meta: { silent: true },
  });
}

/** A short-lived, same-origin URL to stream the video (audited as recording.play). */
export async function playRecording(id: string): Promise<string> {
  return (await unwrap(api.POST('/admin/recordings/{id}/play', path(id)))).url;
}

/** A short-lived URL that downloads the MP4 (audited as recording.download). */
export async function downloadRecordingUrl(id: string): Promise<string> {
  return (await unwrap(api.POST('/admin/recordings/{id}/download', path(id)))).url;
}

/** Starts a same-origin download (the login cookie goes along). */
export function startDownload(url: string): void {
  const a = document.createElement('a');
  a.href = url;
  a.download = '';
  a.rel = 'noopener';
  document.body.appendChild(a);
  a.click();
  a.remove();
}

/** Asks for a download link and starts the download. Errors are toasted. */
export function useDownloadRecording() {
  return useMutation({
    mutationFn: async (id: string) => startDownload(await downloadRecordingUrl(id)),
  });
}

/* ---------- Storage ---------- */

export function useRecordingStorage(enabled = true) {
  return useQuery({
    queryKey: qk.admin.recordingStorage,
    queryFn: () => unwrap(api.GET('/admin/recording-storage')),
    enabled,
  });
}

export function useSaveRecordingStorage() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (body: RecordingStorageInput) => unwrap(api.PUT('/admin/recording-storage', { body })),
    onSuccess: (s: RecordingStorage) => qc.setQueryData(qk.admin.recordingStorage, s),
    meta: { silent: true },
  });
}

export function useTestRecordingStorage() {
  return useMutation({
    mutationFn: (body: RecordingStorageInput) => unwrap(api.POST('/admin/recording-storage/test', { body })),
    meta: { silent: true },
  });
}
