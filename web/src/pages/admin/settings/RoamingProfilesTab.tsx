import { FlaskConical } from 'lucide-react';
import { useState, type FormEvent } from 'react';
import { fieldError } from '@/api/errors';
import { useProfileStorage, useSaveProfileStorage, useTestProfileStorage } from '@/api/storage';
import type { ProfileStorage, ProfileStorageInput } from '@/api/types';
import { ChipInput } from '@/components/ChipInput';
import { ErrorAlert } from '@/components/ErrorAlert';
import { FormField, SwitchField } from '@/components/FormField';
import { FormFooter } from '@/components/FormFooter';
import { Alert, AlertDescription, AlertTitle } from '@/components/ui/alert';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card';
import { Input } from '@/components/ui/input';
import { FullPageSpinner } from '@/components/ui/spinner';
import { Switch } from '@/components/ui/switch';
import { toast } from '@/lib/toast';

/** Settings → Roaming profiles: the S3 bucket persistent profiles of `s3` workspaces are saved to. */
export function RoamingProfilesTab({ canManage }: { canManage: boolean }) {
  const storage = useProfileStorage();
  if (storage.error) return <ErrorAlert error={storage.error} onRetry={() => void storage.refetch()} />;
  if (!storage.data) return <FullPageSpinner />;
  return <ProfileStorageForm storage={storage.data} canManage={canManage} />;
}

function ProfileStorageForm({ storage, canManage }: { storage: ProfileStorage; canManage: boolean }) {
  const save = useSaveProfileStorage();
  const test = useTestProfileStorage();
  const [endpoint, setEndpoint] = useState(storage.endpoint);
  const [region, setRegion] = useState(storage.region);
  const [bucket, setBucket] = useState(storage.bucket);
  const [accessKey, setAccessKey] = useState(storage.access_key_id);
  const [secret, setSecret] = useState('');
  const [clearSecret, setClearSecret] = useState(false);
  const [pathStyle, setPathStyle] = useState(storage.path_style);
  const [prefix, setPrefix] = useState(storage.prefix);
  const [maxSize, setMaxSize] = useState(String(storage.max_size_mb));
  const [exclude, setExclude] = useState<string[]>(storage.exclude);

  const body = (): ProfileStorageInput => ({
    endpoint: endpoint.trim(),
    region: region.trim(),
    bucket: bucket.trim(),
    access_key_id: accessKey.trim(),
    path_style: pathStyle,
    prefix: prefix.trim(),
    max_size_mb: Number(maxSize),
    exclude,
    // Left out: the stored secret is kept (and used by the test); null clears it.
    ...(secret ? { secret_access_key: secret } : clearSecret ? { secret_access_key: null } : {}),
  });

  const onSubmit = (e: FormEvent) => {
    e.preventDefault();
    test.reset();
    save.mutate(body(), {
      onSuccess: (s) => {
        setSecret('');
        setClearSecret(false);
        toast.success(
          s.bucket
            ? 'Roaming profile storage saved. Workspaces with roaming profiles use it.'
            : 'Roaming profiles are off. Profiles stay on the hosts that ran the sessions.',
        );
      },
    });
  };

  const err = save.error;
  const enabled = !!storage.bucket;
  return (
    <form onSubmit={onSubmit}>
      <fieldset disabled={!canManage} className="flex min-w-0 flex-col gap-6">
        <Card>
          <CardHeader>
            <CardTitle className="flex items-center gap-2">
              Roaming profiles
              {enabled ? <Badge variant="success">On</Badge> : <Badge>Off</Badge>}
            </CardTitle>
            <CardDescription>
              With a bucket, workspaces whose profile storage is “Roaming” save each user’s profile to it when a session
              stops and restore it on whichever host runs the next one. Without one, profiles stay on the host that ran the
              session.
            </CardDescription>
          </CardHeader>
          <CardContent className="grid gap-4 sm:grid-cols-2">
            <FormField label="Endpoint" htmlFor="ps-endpoint" hint="Empty: AWS S3 for the region." error={fieldError(err, 'endpoint')}>
              <Input
                id="ps-endpoint"
                type="url"
                spellCheck={false}
                placeholder="https://s3.example.com"
                className="font-mono text-xs"
                value={endpoint}
                onChange={(e) => setEndpoint(e.target.value)}
                data-testid="ps-endpoint"
              />
            </FormField>
            <FormField label="Region" htmlFor="ps-region" error={fieldError(err, 'region')}>
              <Input
                id="ps-region"
                spellCheck={false}
                placeholder="us-east-1"
                value={region}
                onChange={(e) => setRegion(e.target.value)}
                data-testid="ps-region"
              />
            </FormField>
            <FormField label="Bucket" htmlFor="ps-bucket" hint="Empty: roaming profiles are off." error={fieldError(err, 'bucket')}>
              <Input
                id="ps-bucket"
                spellCheck={false}
                value={bucket}
                onChange={(e) => setBucket(e.target.value)}
                data-testid="ps-bucket"
              />
            </FormField>
            <FormField label="Key prefix" htmlFor="ps-prefix" hint="Default: profiles" error={fieldError(err, 'prefix')}>
              <Input
                id="ps-prefix"
                spellCheck={false}
                autoCapitalize="none"
                placeholder="profiles"
                className="font-mono text-xs"
                value={prefix}
                onChange={(e) => setPrefix(e.target.value)}
                data-testid="ps-prefix"
              />
            </FormField>
            <FormField label="Access key ID" htmlFor="ps-access-key" error={fieldError(err, 'access_key_id')}>
              <Input
                id="ps-access-key"
                autoComplete="off"
                spellCheck={false}
                className="font-mono text-xs"
                value={accessKey}
                onChange={(e) => setAccessKey(e.target.value)}
                data-testid="ps-access-key"
              />
            </FormField>
            <FormField
              label="Secret access key"
              htmlFor="ps-secret"
              hint={
                clearSecret
                  ? 'The stored key is removed on save.'
                  : storage.secret_set
                    ? 'Stored. Leave empty to keep it.'
                    : undefined
              }
              error={fieldError(err, 'secret_access_key')}
            >
              <div className="flex items-center gap-2">
                <Input
                  id="ps-secret"
                  type="password"
                  autoComplete="new-password"
                  placeholder={storage.secret_set && !clearSecret ? 'Unchanged' : ''}
                  value={secret}
                  disabled={clearSecret}
                  onChange={(e) => setSecret(e.target.value)}
                  data-testid="ps-secret"
                />
                {storage.secret_set && (
                  <Button
                    variant={clearSecret ? 'secondary' : 'ghost'}
                    size="sm"
                    onClick={() => {
                      setSecret('');
                      setClearSecret((v) => !v);
                    }}
                    data-testid="ps-secret-clear"
                  >
                    {clearSecret ? 'Keep stored' : 'Remove'}
                  </Button>
                )}
              </div>
            </FormField>
            <SwitchField label="Path-style URLs" description="Needed by MinIO, SeaweedFS, Ceph and most self-hosted stores.">
              <Switch checked={pathStyle} onCheckedChange={setPathStyle} data-testid="ps-path-style" />
            </SwitchField>
          </CardContent>
        </Card>

        <Card>
          <CardHeader>
            <CardTitle>What is saved</CardTitle>
          </CardHeader>
          <CardContent className="grid gap-4 sm:grid-cols-2">
            <FormField
              label="Largest profile (MB)"
              htmlFor="ps-max-size"
              hint="Larger profiles are not uploaded and stay on their host (0 = the default, 2048)."
              error={fieldError(err, 'max_size_mb')}
            >
              <Input
                id="ps-max-size"
                type="number"
                required
                min={0}
                max={102400}
                step={1}
                className="tabular-nums"
                value={maxSize}
                onChange={(e) => setMaxSize(e.target.value)}
                data-testid="ps-max-size"
              />
            </FormField>
            <FormField
              label="Left out"
              htmlFor="ps-exclude"
              className="sm:col-span-2"
              hint="Paths under /config not saved, e.g. .cache or Downloads. Press Enter or comma to add."
              error={fieldError(err, 'exclude')}
            >
              <ChipInput id="ps-exclude" value={exclude} onChange={setExclude} placeholder=".cache" />
            </FormField>
          </CardContent>
        </Card>

        {test.data && (
          <Alert variant={test.data.ok ? 'success' : 'destructive'} data-testid="ps-test-result" data-ok={test.data.ok}>
            <AlertTitle>
              {test.data.ok ? 'The bucket works' : 'The bucket test failed'}
              {test.data.latency_ms !== undefined ? ` (${test.data.latency_ms} ms)` : ''}
            </AlertTitle>
            <AlertDescription className="text-foreground/90">{test.data.message}</AlertDescription>
          </Alert>
        )}
        <ErrorAlert error={test.error ?? err} />
      </fieldset>
      {canManage && (
        <FormFooter status="Test writes, reads and deletes a small object with the settings above.">
          <Button
            variant="outline"
            loading={test.isPending}
            disabled={!bucket.trim()}
            title={bucket.trim() ? undefined : 'Enter a bucket first'}
            onClick={() => test.mutate(body())}
            data-testid="ps-test"
          >
            {!test.isPending && <FlaskConical aria-hidden />}
            Test
          </Button>
          <Button type="submit" loading={save.isPending} data-testid="ps-save">
            Save
          </Button>
        </FormFooter>
      )}
    </form>
  );
}
