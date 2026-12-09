import { FlaskConical } from 'lucide-react';
import { useState, type FormEvent } from 'react';
import { fieldError } from '@/api/errors';
import { useRecordingStorage, useSaveRecordingStorage, useTestRecordingStorage } from '@/api/recordings';
import type { RecordingStorage, RecordingStorageInput } from '@/api/types';
import { ErrorAlert } from '@/components/ErrorAlert';
import { FormField, SwitchField } from '@/components/FormField';
import { FormFooter } from '@/components/FormFooter';
import { Alert, AlertDescription, AlertTitle } from '@/components/ui/alert';
import { Button } from '@/components/ui/button';
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card';
import { Input } from '@/components/ui/input';
import { Select } from '@/components/ui/select';
import { FullPageSpinner } from '@/components/ui/spinner';
import { Switch } from '@/components/ui/switch';
import { useCan } from '@/lib/auth';
import { toast } from '@/lib/toast';
import { RecordingsHeader } from './recordings/recordingUi';

const PLACEHOLDERS: { token: string; hint: string }[] = [
  { token: '{username}', hint: 'user name' },
  { token: '{user_id}', hint: 'user id' },
  { token: '{session_id}', hint: 'session id' },
  { token: '{workspace}', hint: 'workspace name' },
  { token: '{date}', hint: 'YYYY-MM-DD' },
  { token: '{yyyy}', hint: 'year' },
  { token: '{mm}', hint: 'month' },
  { token: '{dd}', hint: 'day' },
  { token: '{seq}', hint: 'segment number' },
  { token: '{recording_id}', hint: 'recording id' },
];

export function RecordingStoragePage() {
  const can = useCan();
  const canManage = can('recordings.manage');
  const storage = useRecordingStorage(canManage || can('settings.view'));
  return (
    <div>
      <RecordingsHeader
        description={
          'Where new recordings are written and how they are cut. Existing recordings stay where they are.' +
          (canManage ? '' : ' Read-only: you do not have the recordings.manage permission.')
        }
      />
      {storage.error ? (
        <ErrorAlert error={storage.error} onRetry={() => void storage.refetch()} />
      ) : !storage.data ? (
        <FullPageSpinner />
      ) : (
        <StorageForm storage={storage.data} canManage={canManage} />
      )}
    </div>
  );
}

function StorageForm({ storage, canManage }: { storage: RecordingStorage; canManage: boolean }) {
  const save = useSaveRecordingStorage();
  const test = useTestRecordingStorage();
  const [backend, setBackend] = useState(storage.backend);
  const [endpoint, setEndpoint] = useState(storage.s3.endpoint);
  const [region, setRegion] = useState(storage.s3.region);
  const [bucket, setBucket] = useState(storage.s3.bucket);
  const [accessKey, setAccessKey] = useState(storage.s3.access_key_id);
  const [secret, setSecret] = useState('');
  const [pathStyle, setPathStyle] = useState(storage.s3.path_style);
  const [template, setTemplate] = useState(storage.path_template);
  const [segment, setSegment] = useState(String(storage.segment_minutes));
  const [fps, setFps] = useState(String(storage.fps));

  const body = (): RecordingStorageInput => ({
    backend,
    s3: {
      endpoint: endpoint.trim(),
      region: region.trim(),
      bucket: bucket.trim(),
      access_key_id: accessKey.trim(),
      path_style: pathStyle,
      // Left out: the stored secret is kept (and used by the test).
      ...(secret ? { secret_access_key: secret } : {}),
    },
    path_template: template.trim(),
    segment_minutes: Number(segment),
    fps: Number(fps),
  });

  const onSubmit = (e: FormEvent) => {
    e.preventDefault();
    test.reset();
    save.mutate(body(), {
      onSuccess: () => {
        setSecret('');
        toast.success('Recording storage saved. New recordings use it.');
      },
    });
  };

  const err = save.error;
  const s3 = backend === 's3';
  return (
    <form onSubmit={onSubmit}>
      <fieldset disabled={!canManage} className="flex min-w-0 flex-col gap-6">
        <Card>
          <CardHeader>
            <CardTitle>Storage</CardTitle>
            <CardDescription>
              Local disk keeps recordings in the data directory of the manager; an S3-compatible bucket (AWS, MinIO,
              Ceph, …) keeps them off the host.
            </CardDescription>
          </CardHeader>
          <CardContent className="grid gap-4 sm:grid-cols-2">
            <FormField label="Backend" htmlFor="rs-backend" error={fieldError(err, 'backend')}>
              <Select
                id="rs-backend"
                value={backend}
                onChange={(e) => setBackend(e.target.value as RecordingStorage['backend'])}
                data-testid="rs-backend"
              >
                <option value="local">Local disk</option>
                <option value="s3">S3-compatible bucket</option>
              </Select>
            </FormField>
            {!s3 && (
              <FormField label="Directory" htmlFor="rs-local-path" hint="Set by the installation (data directory).">
                <Input id="rs-local-path" value={storage.local_path} readOnly disabled className="font-mono text-xs" />
              </FormField>
            )}
            {s3 && (
              <>
                <FormField
                  label="Endpoint"
                  htmlFor="rs-endpoint"
                  hint="Empty: AWS S3 for the region."
                  error={fieldError(err, 's3.endpoint')}
                >
                  <Input
                    id="rs-endpoint"
                    type="url"
                    spellCheck={false}
                    placeholder="https://s3.example.com"
                    className="font-mono text-xs"
                    value={endpoint}
                    onChange={(e) => setEndpoint(e.target.value)}
                    data-testid="rs-endpoint"
                  />
                </FormField>
                <FormField label="Region" htmlFor="rs-region" error={fieldError(err, 's3.region')}>
                  <Input
                    id="rs-region"
                    spellCheck={false}
                    placeholder="us-east-1"
                    value={region}
                    onChange={(e) => setRegion(e.target.value)}
                    data-testid="rs-region"
                  />
                </FormField>
                <FormField label="Bucket" htmlFor="rs-bucket" error={fieldError(err, 's3.bucket')}>
                  <Input
                    id="rs-bucket"
                    required
                    spellCheck={false}
                    value={bucket}
                    onChange={(e) => setBucket(e.target.value)}
                    data-testid="rs-bucket"
                  />
                </FormField>
                <FormField label="Access key ID" htmlFor="rs-access-key" error={fieldError(err, 's3.access_key_id')}>
                  <Input
                    id="rs-access-key"
                    autoComplete="off"
                    spellCheck={false}
                    className="font-mono text-xs"
                    value={accessKey}
                    onChange={(e) => setAccessKey(e.target.value)}
                    data-testid="rs-access-key"
                  />
                </FormField>
                <FormField
                  label="Secret access key"
                  htmlFor="rs-secret"
                  hint={storage.s3.secret_set ? 'Stored. Leave empty to keep it.' : undefined}
                  error={fieldError(err, 's3.secret_access_key')}
                >
                  <Input
                    id="rs-secret"
                    type="password"
                    autoComplete="new-password"
                    placeholder={storage.s3.secret_set ? 'Unchanged' : ''}
                    value={secret}
                    onChange={(e) => setSecret(e.target.value)}
                    data-testid="rs-secret"
                  />
                </FormField>
                <SwitchField label="Path-style URLs" description="Needed by MinIO and most self-hosted stores.">
                  <Switch checked={pathStyle} onCheckedChange={setPathStyle} data-testid="rs-path-style" />
                </SwitchField>
              </>
            )}
          </CardContent>
        </Card>

        <Card>
          <CardHeader>
            <CardTitle>Files</CardTitle>
          </CardHeader>
          <CardContent className="grid gap-4 sm:grid-cols-2">
            <FormField
              label="Path template"
              htmlFor="rs-template"
              className="sm:col-span-2"
              hint="Object path of each new recording file, relative to the bucket or directory. Click a placeholder to add it."
              error={fieldError(err, 'path_template')}
            >
              <Input
                id="rs-template"
                required
                spellCheck={false}
                autoCapitalize="none"
                className="font-mono text-xs"
                placeholder="{yyyy}/{mm}/{dd}/{username}/{session_id}-{seq}.mp4"
                value={template}
                onChange={(e) => setTemplate(e.target.value)}
                data-testid="rs-template"
              />
            </FormField>
            <ul className="-mt-2 flex flex-wrap gap-x-3 gap-y-1 text-xs sm:col-span-2">
              {PLACEHOLDERS.map((p) => (
                <li key={p.token}>
                  <button
                    type="button"
                    className="cursor-pointer font-mono text-primary hover:underline disabled:cursor-default disabled:text-muted-foreground disabled:no-underline"
                    onClick={() => setTemplate((t) => t + p.token)}
                    title={`Add ${p.token}`}
                  >
                    {p.token}
                  </button>{' '}
                  <span className="text-muted-foreground">{p.hint}</span>
                </li>
              ))}
            </ul>
            <FormField
              label="Segment length (minutes)"
              htmlFor="rs-segment"
              hint="A new file starts after this many minutes (5–720)."
              error={fieldError(err, 'segment_minutes')}
            >
              <Input
                id="rs-segment"
                type="number"
                required
                min={5}
                max={720}
                step={1}
                className="tabular-nums"
                value={segment}
                onChange={(e) => setSegment(e.target.value)}
                data-testid="rs-segment"
              />
            </FormField>
            <FormField
              label="Frames per second"
              htmlFor="rs-fps"
              hint="At most (1–30). Frames are only written when the screen changes."
              error={fieldError(err, 'fps')}
            >
              <Input
                id="rs-fps"
                type="number"
                required
                min={1}
                max={30}
                step={1}
                className="tabular-nums"
                value={fps}
                onChange={(e) => setFps(e.target.value)}
                data-testid="rs-fps"
              />
            </FormField>
          </CardContent>
        </Card>

        {test.data && (
          <Alert variant={test.data.ok ? 'success' : 'destructive'} data-testid="rs-test-result" data-ok={test.data.ok}>
            <AlertTitle>
              {test.data.ok ? 'The storage works' : 'The storage test failed'}
              {test.data.latency_ms !== undefined ? ` (${test.data.latency_ms} ms)` : ''}
            </AlertTitle>
            <AlertDescription className="text-foreground/90">{test.data.message}</AlertDescription>
          </Alert>
        )}
        <ErrorAlert error={test.error ?? err} />
      </fieldset>
      {canManage && (
        <FormFooter status="Test writes, reads and deletes a small file with the settings above.">
          <Button
            variant="outline"
            loading={test.isPending}
            onClick={() => test.mutate(body())}
            data-testid="rs-test"
          >
            {!test.isPending && <FlaskConical aria-hidden />}
            Test
          </Button>
          <Button type="submit" loading={save.isPending} data-testid="save">
            Save
          </Button>
        </FormFooter>
      )}
    </form>
  );
}
