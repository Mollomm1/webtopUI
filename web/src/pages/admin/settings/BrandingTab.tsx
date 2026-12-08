import { ImageUp, MonitorSmartphone, RotateCcw, X } from 'lucide-react';
import { useRef, useState, type ChangeEvent, type FormEvent } from 'react';
import { DEFAULT_BRANDING, useInfo } from '@/api/auth';
import { useSaveBranding } from '@/api/adminPlatform';
import { fieldError } from '@/api/errors';
import type { Branding } from '@/api/types';
import { ErrorAlert } from '@/components/ErrorAlert';
import { FormField } from '@/components/FormField';
import { FormFooter } from '@/components/FormFooter';
import { Alert, AlertDescription } from '@/components/ui/alert';
import { Button } from '@/components/ui/button';
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card';
import { Input } from '@/components/ui/input';
import { FullPageSpinner } from '@/components/ui/spinner';
import { Textarea } from '@/components/ui/textarea';
import { foregroundFor, isHexColor } from '@/lib/branding';
import { toast } from '@/lib/toast';

/** Uploaded logos are stored inline as data URIs: keep them small. */
const MAX_LOGO_BYTES = 256 * 1024;
const DEFAULT_COLOR = '#4f46e5';

export function BrandingTab({ canManage }: { canManage: boolean }) {
  const info = useInfo();
  if (info.error) return <ErrorAlert error={info.error} onRetry={() => void info.refetch()} />;
  if (!info.data) return <FullPageSpinner />;
  return <BrandingForm initial={{ ...DEFAULT_BRANDING, ...info.data.branding }} canManage={canManage} />;
}

function BrandingForm({ initial, canManage }: { initial: Branding; canManage: boolean }) {
  const save = useSaveBranding();
  const [draft, setDraft] = useState<Branding>(initial);
  const fileRef = useRef<HTMLInputElement>(null);
  const [fileError, setFileError] = useState<string | null>(null);
  const dirty = JSON.stringify(draft) !== JSON.stringify(initial);
  const set = <K extends keyof Branding>(key: K, value: Branding[K]) => setDraft((d) => ({ ...d, [key]: value }));

  const onFile = (e: ChangeEvent<HTMLInputElement>) => {
    const file = e.target.files?.[0];
    e.target.value = '';
    setFileError(null);
    if (!file) return;
    if (!file.type.startsWith('image/')) return setFileError('Choose an image file (PNG, SVG, JPEG, WebP).');
    if (file.size > MAX_LOGO_BYTES) {
      return setFileError(`The image is ${Math.round(file.size / 1024)} KB; the limit is ${MAX_LOGO_BYTES / 1024} KB.`);
    }
    const reader = new FileReader();
    reader.onload = () => set('logo_url', String(reader.result));
    reader.onerror = () => setFileError('Could not read the file.');
    reader.readAsDataURL(file);
  };

  const onSubmit = (e: FormEvent) => {
    e.preventDefault();
    const body: Branding = {
      product_name: draft.product_name.trim(),
      page_title: draft.page_title.trim(),
      logo_url: draft.logo_url.trim(),
      primary_color: draft.primary_color.trim().toLowerCase(),
      login_notice: draft.login_notice.trim(),
    };
    save.mutate(body, {
      onSuccess: (b) => {
        setDraft({ ...DEFAULT_BRANDING, ...b });
        toast.success('Branding saved.');
      },
    });
  };

  const err = save.error;
  const color = isHexColor(draft.primary_color) ? draft.primary_color : '';
  const isDataUri = draft.logo_url.startsWith('data:');

  return (
    <form onSubmit={onSubmit}>
      <fieldset disabled={!canManage} className="grid min-w-0 gap-6 lg:grid-cols-[3fr_2fr]">
        <div className="flex flex-col gap-6">
          <Card>
            <CardHeader>
              <CardTitle>Names</CardTitle>
            </CardHeader>
            <CardContent className="grid gap-4 sm:grid-cols-2">
              <FormField
                label="Product name"
                htmlFor="brand-name"
                hint="In the header and on the sign-in page."
                error={fieldError(err, 'product_name')}
              >
                <Input
                  id="brand-name"
                  maxLength={60}
                  placeholder={DEFAULT_BRANDING.product_name}
                  value={draft.product_name}
                  onChange={(e) => set('product_name', e.target.value)}
                  data-testid="brand-product-name"
                />
              </FormField>
              <FormField
                label="Browser tab title"
                htmlFor="brand-title"
                hint="Empty: the product name."
                error={fieldError(err, 'page_title')}
              >
                <Input
                  id="brand-title"
                  maxLength={80}
                  placeholder={draft.product_name || DEFAULT_BRANDING.page_title}
                  value={draft.page_title}
                  onChange={(e) => set('page_title', e.target.value)}
                  data-testid="brand-page-title"
                />
              </FormField>
            </CardContent>
          </Card>

          <Card>
            <CardHeader>
              <CardTitle>Logo</CardTitle>
              <CardDescription>An https URL, or upload a small image (up to {MAX_LOGO_BYTES / 1024} KB).</CardDescription>
            </CardHeader>
            <CardContent className="flex flex-col gap-3">
              <div className="flex items-center gap-2">
                <Input
                  aria-label="Logo URL"
                  type={isDataUri ? 'text' : 'url'}
                  placeholder="https://example.com/logo.svg"
                  value={isDataUri ? 'Uploaded image' : draft.logo_url}
                  readOnly={isDataUri}
                  onChange={(e) => set('logo_url', e.target.value)}
                  data-testid="brand-logo-url"
                />
                <input ref={fileRef} type="file" accept="image/*" className="hidden" onChange={onFile} />
                <Button variant="outline" onClick={() => fileRef.current?.click()} data-testid="brand-logo-upload">
                  <ImageUp aria-hidden />
                  Upload
                </Button>
                {draft.logo_url && (
                  <Button size="icon" variant="ghost" aria-label="Remove logo" title="Remove" onClick={() => set('logo_url', '')}>
                    <X />
                  </Button>
                )}
              </div>
              {(fileError || fieldError(err, 'logo_url')) && (
                <p className="text-xs text-destructive">{fileError ?? fieldError(err, 'logo_url')}</p>
              )}
            </CardContent>
          </Card>

          <Card>
            <CardHeader>
              <CardTitle>Color</CardTitle>
              <CardDescription>Buttons, links and focus rings. Empty: the built-in theme.</CardDescription>
            </CardHeader>
            <CardContent className="flex flex-wrap items-center gap-2">
              <input
                type="color"
                aria-label="Pick a color"
                className="h-9 w-12 cursor-pointer rounded-md border bg-card p-1 disabled:cursor-not-allowed"
                value={color || DEFAULT_COLOR}
                onChange={(e) => set('primary_color', e.target.value)}
                data-testid="brand-color-picker"
              />
              <Input
                aria-label="Color (hex)"
                className="w-32 font-mono"
                placeholder="#rrggbb"
                pattern="#[0-9a-fA-F]{6}"
                value={draft.primary_color}
                onChange={(e) => set('primary_color', e.target.value)}
                data-testid="brand-color"
              />
              {draft.primary_color && (
                <Button variant="ghost" size="sm" onClick={() => set('primary_color', '')}>
                  <RotateCcw aria-hidden />
                  Built-in theme
                </Button>
              )}
              {fieldError(err, 'primary_color') && (
                <p className="w-full text-xs text-destructive">{fieldError(err, 'primary_color')}</p>
              )}
            </CardContent>
          </Card>

          <Card>
            <CardHeader>
              <CardTitle>Sign-in notice</CardTitle>
              <CardDescription>Shown above the sign-in form, e.g. an acceptable-use notice.</CardDescription>
            </CardHeader>
            <CardContent>
              <Textarea
                aria-label="Sign-in notice"
                rows={3}
                maxLength={2000}
                value={draft.login_notice}
                onChange={(e) => set('login_notice', e.target.value)}
                data-testid="brand-login-notice"
              />
              {fieldError(err, 'login_notice') && (
                <p className="mt-1 text-xs text-destructive">{fieldError(err, 'login_notice')}</p>
              )}
            </CardContent>
          </Card>
          <ErrorAlert error={err} />
        </div>

        <BrandingPreview branding={draft} />
      </fieldset>
      {canManage && (
        <FormFooter status={dirty ? 'Unsaved changes' : undefined}>
          <Button variant="outline" disabled={!dirty || save.isPending} onClick={() => setDraft(initial)}>
            Discard
          </Button>
          <Button type="submit" loading={save.isPending} disabled={!dirty} data-testid="brand-save">
            Save
          </Button>
        </FormFooter>
      )}
    </form>
  );
}

function BrandingPreview({ branding }: { branding: Branding }) {
  const color = isHexColor(branding.primary_color) ? branding.primary_color : DEFAULT_COLOR;
  const name = branding.product_name.trim() || DEFAULT_BRANDING.product_name;
  return (
    <Card className="self-start lg:sticky lg:top-4">
      <CardHeader>
        <CardTitle>Preview</CardTitle>
        <CardDescription>Sign-in page</CardDescription>
      </CardHeader>
      <CardContent>
        <div className="flex flex-col items-center gap-4 rounded-lg border bg-background p-6" data-testid="brand-preview">
          <div className="flex items-center gap-2">
            {branding.logo_url ? (
              <img src={branding.logo_url} alt="" className="h-10 max-w-40 object-contain" />
            ) : (
              <span
                className="flex size-10 items-center justify-center rounded-lg"
                style={{ background: color, color: foregroundFor(color) }}
              >
                <MonitorSmartphone className="size-5" aria-hidden />
              </span>
            )}
            <span className="text-lg font-semibold">{name}</span>
          </div>
          {branding.login_notice.trim() && (
            <Alert className="w-full">
              <AlertDescription className="text-xs whitespace-pre-line">{branding.login_notice}</AlertDescription>
            </Alert>
          )}
          <div className="flex w-full flex-col gap-2">
            <div className="h-8 rounded-md border bg-card" />
            <div className="h-8 rounded-md border bg-card" />
            <div
              className="flex h-8 items-center justify-center rounded-md text-xs font-medium"
              style={{ background: color, color: foregroundFor(color) }}
            >
              Sign in
            </div>
          </div>
        </div>
      </CardContent>
    </Card>
  );
}
