import { useState, type FormEvent } from 'react';
import { useSaveSystemSettings, useSystemSettings } from '@/api/admin';
import type { PolicyValues } from '@/api/types';
import { ErrorAlert } from '@/components/ErrorAlert';
import { FormFooter } from '@/components/FormFooter';
import { PageHeader } from '@/components/PageHeader';
import { PolicyEditor } from '@/components/PolicyEditor';
import { Button } from '@/components/ui/button';
import { FullPageSpinner } from '@/components/ui/spinner';
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs';
import { useCan } from '@/lib/auth';
import { toast } from '@/lib/toast';
import { BrandingTab } from './settings/BrandingTab';
import { MappingsTab } from './settings/MappingsTab';
import { RoamingProfilesTab } from './settings/RoamingProfilesTab';

const DESCRIPTIONS: Record<string, string> = {
  policies: 'Defaults for every session. Groups and workspaces can override them.',
  mappings: 'Storage and files added to sessions.',
  branding: 'Name, logo and colors of this installation.',
  roaming: 'Where roaming profiles are saved so they follow users from host to host.',
};

export function SettingsPage() {
  const canManage = useCan()('settings.manage');
  const [tab, setTab] = useState('policies');
  return (
    <div>
      <PageHeader
        title="Settings"
        description={
          DESCRIPTIONS[tab] + (canManage ? '' : ' Read-only: you do not have the settings.manage permission.')
        }
      />
      <Tabs value={tab} onValueChange={setTab}>
        <TabsList>
          <TabsTrigger value="policies" data-testid="tab-policies">
            Policies
          </TabsTrigger>
          <TabsTrigger value="mappings" data-testid="tab-mappings">
            Mappings
          </TabsTrigger>
          <TabsTrigger value="branding" data-testid="tab-branding">
            Branding
          </TabsTrigger>
          <TabsTrigger value="roaming" data-testid="tab-roaming">
            Roaming profiles
          </TabsTrigger>
        </TabsList>
        <TabsContent value="policies">
          <PoliciesTab canManage={canManage} />
        </TabsContent>
        <TabsContent value="mappings">
          <MappingsTab canManage={canManage} />
        </TabsContent>
        <TabsContent value="branding">
          <BrandingTab canManage={canManage} />
        </TabsContent>
        <TabsContent value="roaming">
          <RoamingProfilesTab canManage={canManage} />
        </TabsContent>
      </Tabs>
    </div>
  );
}

function PoliciesTab({ canManage }: { canManage: boolean }) {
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

  if (settings.error) return <ErrorAlert error={settings.error} onRetry={() => void settings.refetch()} />;
  if (!settings.data) return <FullPageSpinner />;
  return (
    <form onSubmit={onSubmit}>
      <PolicyEditor scope="system" value={values} onChange={setDraft} disabled={!canManage} />
      {canManage && (
        <FormFooter status={draft ? 'Unsaved changes' : undefined}>
          <Button variant="outline" disabled={!draft || save.isPending} onClick={() => setDraft(null)}>
            Discard
          </Button>
          <Button type="submit" loading={save.isPending} data-testid="policy-save">
            Save
          </Button>
        </FormFooter>
      )}
    </form>
  );
}
