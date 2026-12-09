import { Play } from 'lucide-react';
import { useState, type FormEvent } from 'react';
import { useMyZones } from '@/api/hosts';
import type { LaunchExtras } from '@/api/sessions';
import type { CatalogItem, LaunchField } from '@/api/types';
import { Button } from '@/components/ui/button';
import { Checkbox } from '@/components/ui/checkbox';
import { Dialog, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog';
import { Input } from '@/components/ui/input';
import { Select } from '@/components/ui/select';
import { BannerAlert } from './BannerAlert';
import { FieldError } from './ErrorAlert';
import { FormField } from './FormField';
import { RecordingNotice } from './RecordingNotice';
import { WorkspaceThumb } from './WorkspaceThumb';

/** True when launching `item` needs the options dialog first. */
export function needsLaunchOptions(item: CatalogItem): boolean {
  return (
    (item.launch_form?.length ?? 0) > 0 ||
    (item.network_choice === 'user' && (item.networks?.length ?? 0) > 0) ||
    item.profile_mode === 'opt_in' ||
    (item.egress_gateways?.length ?? 0) > 0 ||
    item.zone_choice
  );
}

/** '' = no egress_gateway_id: the default gateway (or direct). */
function initialGateway(item: CatalogItem): string {
  const choices = item.egress_gateways ?? [];
  if (item.egress_default && choices.some((g) => g.id === item.egress_default)) return item.egress_default;
  return '';
}

function initialValue(f: LaunchField): string {
  if (f.type === 'checkbox') return f.default === 'true' ? 'true' : 'false';
  if (f.type === 'select') return f.options.includes(f.default) ? f.default : f.required ? '' : (f.default ?? '');
  return f.default ?? '';
}

function validate(fields: LaunchField[], values: Record<string, string>): Record<string, string> {
  const errors: Record<string, string> = {};
  for (const f of fields) {
    const v = values[f.key] ?? '';
    if (f.type !== 'checkbox' && f.required && !v.trim()) errors[f.key] = 'Required';
    else if (f.type === 'text' && f.max_length > 0 && v.length > f.max_length) errors[f.key] = `At most ${f.max_length} characters`;
    else if (f.type === 'select' && v && !f.options.includes(v)) errors[f.key] = 'Pick one of the options';
  }
  return errors;
}

/** Collects launch-form values, the network and the profile choice before launching. */
export function LaunchOptionsDialog({
  item,
  onClose,
  onLaunch,
}: {
  item: CatalogItem | null;
  onClose: () => void;
  onLaunch: (item: CatalogItem, extras: LaunchExtras) => void;
}) {
  return (
    <Dialog open={!!item} onOpenChange={(o) => !o && onClose()} className="max-w-xl">
      {item && <LaunchOptionsForm item={item} onClose={onClose} onLaunch={onLaunch} />}
    </Dialog>
  );
}

function LaunchOptionsForm({
  item,
  onClose,
  onLaunch,
}: {
  item: CatalogItem;
  onClose: () => void;
  onLaunch: (item: CatalogItem, extras: LaunchExtras) => void;
}) {
  const fields = item.launch_form ?? [];
  const networks = item.network_choice === 'user' ? (item.networks ?? []) : [];
  const [values, setValues] = useState<Record<string, string>>(() =>
    Object.fromEntries(fields.map((f) => [f.key, initialValue(f)])),
  );
  const [network, setNetwork] = useState(networks[0] ?? '');
  const [keepProfile, setKeepProfile] = useState(item.profile_exists);
  const gateways = item.egress_gateways ?? [];
  const defaultListed = !!item.egress_default && gateways.some((g) => g.id === item.egress_default);
  const [gateway, setGateway] = useState(() => initialGateway(item));
  const zones = useMyZones(item.zone_choice);
  // '' = Automatic: no zone_id, the scheduler picks.
  const [zone, setZone] = useState('');
  const [submitted, setSubmitted] = useState(false);
  const errors = validate(fields, values);

  const onSubmit = (e: FormEvent) => {
    e.preventDefault();
    setSubmitted(true);
    if (Object.keys(errors).length > 0) return;
    const extras: LaunchExtras = {};
    if (fields.length > 0) extras.launch_values = values;
    if (networks.length > 0) extras.network = network;
    if (item.profile_mode === 'opt_in') extras.persistent_profile = keepProfile;
    if (gateways.length > 0 && gateway) extras.egress_gateway_id = gateway;
    if (item.zone_choice && zone) extras.zone_id = zone;
    onLaunch(item, extras);
  };

  const set = (key: string, v: string) => setValues((cur) => ({ ...cur, [key]: v }));

  return (
    <form onSubmit={onSubmit} noValidate data-testid="launch-options">
      <DialogHeader>
        <div className="flex items-center gap-3">
          <WorkspaceThumb src={item.thumbnail_url} family={item.family} className="size-10" />
          <div className="flex min-w-0 flex-col gap-0.5">
            <DialogTitle className="truncate">Launch {item.name}</DialogTitle>
            <DialogDescription>Choose the options for this session.</DialogDescription>
          </div>
        </div>
      </DialogHeader>
      <div className="flex flex-col gap-4">
        <BannerAlert banner={item.banner} />
        {item.recording && <RecordingNotice />}
        {fields.map((f) => {
          const id = `launch-${f.key}`;
          const err = submitted ? errors[f.key] : undefined;
          if (f.type === 'checkbox') {
            return (
              <div key={f.key} className="flex flex-col gap-1">
                <label htmlFor={id} className="flex cursor-pointer items-start gap-2.5 text-sm">
                  <Checkbox
                    id={id}
                    className="mt-0.5"
                    checked={values[f.key] === 'true'}
                    onChange={(e) => set(f.key, e.target.checked ? 'true' : 'false')}
                    data-testid={`launch-field-${f.key}`}
                  />
                  <span className="flex flex-col gap-0.5">
                    <span className="font-medium">{f.label || f.key}</span>
                    {f.description && <span className="text-xs text-muted-foreground">{f.description}</span>}
                  </span>
                </label>
                <FieldError message={err} />
              </div>
            );
          }
          return (
            <FormField
              key={f.key}
              htmlFor={id}
              label={
                <>
                  {f.label || f.key}
                  {f.required && <span className="text-destructive">*</span>}
                </>
              }
              hint={f.description || undefined}
              error={err}
            >
              {f.type === 'select' ? (
                <Select
                  id={id}
                  value={values[f.key]}
                  onChange={(e) => set(f.key, e.target.value)}
                  aria-invalid={!!err || undefined}
                  data-testid={`launch-field-${f.key}`}
                >
                  {(!f.required || !f.options.includes(values[f.key])) && <option value="">—</option>}
                  {f.options.map((o) => (
                    <option key={o} value={o}>
                      {o}
                    </option>
                  ))}
                </Select>
              ) : (
                <Input
                  id={id}
                  value={values[f.key]}
                  maxLength={f.max_length > 0 ? f.max_length : undefined}
                  onChange={(e) => set(f.key, e.target.value)}
                  aria-invalid={!!err || undefined}
                  data-testid={`launch-field-${f.key}`}
                />
              )}
            </FormField>
          );
        })}
        {networks.length > 0 && (
          <FormField label="Network" htmlFor="launch-network" hint="The network the desktop joins.">
            <Select id="launch-network" value={network} onChange={(e) => setNetwork(e.target.value)} data-testid="launch-network">
              {networks.map((n) => (
                <option key={n} value={n}>
                  {n}
                </option>
              ))}
            </Select>
          </FormField>
        )}
        {gateways.length > 0 && (
          <FormField
            label="Internet connection"
            htmlFor="launch-egress"
            hint={gateways.find((g) => g.id === gateway)?.description || 'Where the session’s internet traffic leaves from.'}
          >
            <Select id="launch-egress" value={gateway} onChange={(e) => setGateway(e.target.value)} data-testid="launch-egress">
              {!defaultListed && (
                <option value="">{item.egress_default ? 'Default (set by your administrator)' : 'Direct (no gateway)'}</option>
              )}
              {gateways.map((g) => (
                <option key={g.id} value={g.id}>
                  {g.name}
                  {g.id === item.egress_default ? ' (default)' : ''}
                </option>
              ))}
            </Select>
          </FormField>
        )}
        {item.zone_choice && (
          <FormField
            label="Location"
            htmlFor="launch-zone"
            hint={
              zones.error
                ? 'The locations could not be loaded; the session starts wherever there is room.'
                : zone
                  ? zones.data?.find((z) => z.id === zone)?.description || undefined
                  : 'Wherever there is room, preferring the default location.'
            }
          >
            <Select
              id="launch-zone"
              value={zone}
              onChange={(e) => setZone(e.target.value)}
              disabled={!zones.data}
              data-testid="launch-zone"
            >
              <option value="">Automatic</option>
              {(zones.data ?? []).map((z) => (
                <option key={z.id} value={z.id}>
                  {z.name}
                  {z.is_default ? ' (default)' : ''}
                </option>
              ))}
            </Select>
          </FormField>
        )}
        {item.profile_mode === 'opt_in' && (
          <label htmlFor="launch-profile" className="flex cursor-pointer items-start gap-2.5 rounded-lg border px-3 py-2.5 text-sm">
            <Checkbox
              id="launch-profile"
              className="mt-0.5"
              checked={keepProfile}
              onChange={(e) => setKeepProfile(e.target.checked)}
              data-testid="launch-persistent-profile"
            />
            <span className="flex flex-col gap-0.5">
              <span className="font-medium">Keep my files (persistent profile)</span>
              <span className="text-xs text-muted-foreground">
                {item.profile_exists
                  ? 'Continue with the files and settings of your previous sessions.'
                  : 'Save your files and settings for the next session.'}{' '}
                You can run one session of this workspace at a time with a profile.
              </span>
            </span>
          </label>
        )}
      </div>
      <DialogFooter>
        <Button variant="outline" onClick={onClose}>
          Cancel
        </Button>
        <Button type="submit" data-testid="launch-confirm">
          <Play aria-hidden />
          Launch
        </Button>
      </DialogFooter>
    </form>
  );
}
