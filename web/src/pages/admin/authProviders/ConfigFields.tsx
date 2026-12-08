import { fieldError } from '@/api/errors';
import type { AuthProviderKind } from '@/api/types';
import { CopyButton } from '@/components/CopyButton';
import { FormField, SwitchField } from '@/components/FormField';
import { KeyValueEditor, type KeyValuePair } from '@/components/KeyValueEditor';
import { Input } from '@/components/ui/input';
import { Switch } from '@/components/ui/switch';
import { Textarea } from '@/components/ui/textarea';
import { cn } from '@/lib/utils';
import { PROVIDER_FIELDS, type ConfigDraft, type ConfigDraftValue, type FieldSpec } from './providerFields';

/** The config form of one provider kind, driven by PROVIDER_FIELDS. */
export function ConfigFields({
  kind,
  value,
  onChange,
  error,
}: {
  kind: AuthProviderKind;
  value: ConfigDraft;
  onChange: (value: ConfigDraft) => void;
  error: unknown;
}) {
  const set = (key: string, v: ConfigDraftValue) => onChange({ ...value, [key]: v });
  return (
    <>
      {PROVIDER_FIELDS[kind].map((f) => (
        <ConfigField
          key={f.key}
          spec={f}
          value={value[f.key]}
          onChange={(v) => set(f.key, v)}
          error={fieldError(error, `config.${f.key}`) ?? fieldError(error, f.key)}
        />
      ))}
    </>
  );
}

function ConfigField({
  spec,
  value,
  onChange,
  error,
}: {
  spec: FieldSpec;
  value: ConfigDraftValue | undefined;
  onChange: (v: ConfigDraftValue) => void;
  error?: string;
}) {
  const id = `cfg-${spec.key}`;
  const wide = cn(spec.wide && 'sm:col-span-2');

  switch (spec.type) {
    case 'bool':
      return (
        <div className={wide}>
          <SwitchField label={spec.label} description={spec.hint}>
            <Switch checked={value === true} onCheckedChange={onChange} data-testid={id} />
          </SwitchField>
        </div>
      );
    case 'map':
      return (
        <FormField label={spec.label} hint={spec.hint} error={error} className={wide}>
          <KeyValueEditor
            value={Array.isArray(value) ? value : ([] as KeyValuePair[])}
            onChange={onChange}
            keyPlaceholder={spec.keyPlaceholder}
            valuePlaceholder={spec.valuePlaceholder}
            addLabel="Add attribute"
            data-testid={id}
          />
        </FormField>
      );
    case 'readonly': {
      const text = typeof value === 'string' ? value : '';
      return (
        <FormField label={spec.label} hint={spec.hint} className={wide}>
          {text ? (
            <div className="relative">
              <pre
                className="max-h-48 overflow-auto rounded-md border bg-muted/50 p-3 font-mono text-[11px] leading-relaxed"
                data-testid={id}
              >
                {text}
              </pre>
              <CopyButton value={text} className="absolute top-2 right-2" />
            </div>
          ) : (
            <p className="text-sm text-muted-foreground">Generated when the provider is saved.</p>
          )}
        </FormField>
      );
    }
    case 'textarea':
      return (
        <FormField label={spec.label} htmlFor={id} hint={spec.hint} error={error} className={wide}>
          <Textarea
            id={id}
            rows={4}
            spellCheck={false}
            className={cn(spec.mono && 'font-mono text-xs')}
            placeholder={spec.placeholder}
            value={typeof value === 'string' ? value : ''}
            onChange={(e) => onChange(e.target.value)}
            data-testid={id}
          />
        </FormField>
      );
    default:
      return (
        <FormField label={spec.label} htmlFor={id} hint={spec.hint} error={error} className={wide}>
          <Input
            id={id}
            type={spec.type === 'url' ? 'url' : 'text'}
            required={'required' in spec && spec.required}
            spellCheck={false}
            autoCapitalize="none"
            className={cn('mono' in spec && spec.mono && 'font-mono')}
            placeholder={'placeholder' in spec ? spec.placeholder : undefined}
            value={typeof value === 'string' ? value : ''}
            onChange={(e) => onChange(e.target.value)}
            data-testid={id}
          />
        </FormField>
      );
  }
}
