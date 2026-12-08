import { useState, type FormEvent } from 'react';
import { useSaveSystemSettings, useSystemSettings } from '@/api/admin';
import type { PolicyValues } from '@/api/types';
import { ErrorAlert } from '@/components/ErrorAlert';
import { FormFooter } from '@/components/FormFooter';
import { PageHeader } from '@/components/PageHeader';
import { PolicyEditor } from '@/components/PolicyEditor';
import { Button } from '@/components/ui/button';
import { FullPageSpinner } from '@/components/ui/spinner';
import { toast } from '@/lib/toast';

export function SettingsPage() {
  const settings = useSystemSettings();
  const save = useSaveSystemSettings();
  const [draft, setDraft] = useState<PolicyValues | null>(null);
  const values = draft ?? settings.data?.values ?? {};

  const onSubmit = (e: FormEvent) => {
    e.preventDefault();
    save.mutate(values, {
      onSuccess: () => {
        setDraft(null);
        toast.success('System settings saved.');
      },
    });
  };

  return (
    <form onSubmit={onSubmit}>
      <PageHeader
        title="System settings"
        description="Defaults for every session. Groups and workspaces can override them."
      />
      {settings.error ? (
        <ErrorAlert error={settings.error} onRetry={() => void settings.refetch()} />
      ) : !settings.data ? (
        <FullPageSpinner />
      ) : (
        <>
          <PolicyEditor scope="system" value={values} onChange={setDraft} />
          <FormFooter status={draft ? 'Unsaved changes' : undefined}>
            <Button variant="outline" disabled={!draft || save.isPending} onClick={() => setDraft(null)}>
              Discard
            </Button>
            <Button type="submit" loading={save.isPending} data-testid="policy-save">
              Save
            </Button>
          </FormFooter>
        </>
      )}
    </form>
  );
}
