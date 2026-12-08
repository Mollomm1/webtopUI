import { useTestAuthProvider } from '@/api/adminAccess';
import type { AuthProvider } from '@/api/types';
import { toast } from '@/lib/toast';

/** Runs the provider's connection test and reports the result as a toast. */
export function useProviderTest() {
  const test = useTestAuthProvider();
  const run = (p: AuthProvider) =>
    test.mutate(p.id, {
      onSuccess: (r) =>
        r.ok ? toast.success(`${p.name}: ${r.message || 'connection works.'}`) : toast.error(`${p.name}: ${r.message}`),
    });
  return { run, busyId: test.isPending ? test.variables : undefined };
}
