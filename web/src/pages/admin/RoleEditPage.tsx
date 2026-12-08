import { useNavigate, useParams } from '@tanstack/react-router';
import { useState, type FormEvent } from 'react';
import { useGroups } from '@/api/admin';
import { useCreateRole, usePermissions, useRole, useUpdateRole } from '@/api/adminAccess';
import { fieldError } from '@/api/errors';
import type { Permission, Role, RoleInput } from '@/api/types';
import { BackLink } from '@/components/BackLink';
import { ErrorAlert } from '@/components/ErrorAlert';
import { FormField } from '@/components/FormField';
import { FormFooter } from '@/components/FormFooter';
import { MultiSelect } from '@/components/MultiSelect';
import { PageHeader } from '@/components/PageHeader';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card';
import { Checkbox } from '@/components/ui/checkbox';
import { Input } from '@/components/ui/input';
import { FullPageSpinner } from '@/components/ui/spinner';
import { Textarea } from '@/components/ui/textarea';
import { useCan } from '@/lib/auth';
import { toast } from '@/lib/toast';

export function RoleEditPage() {
  const { roleId } = useParams({ strict: false }) as { roleId?: string };
  const role = useRole(roleId);

  if (roleId && !role.data) {
    return (
      <div>
        <BackLink to="/admin/roles">Roles</BackLink>
        {role.error ? <ErrorAlert error={role.error} onRetry={() => void role.refetch()} /> : <FullPageSpinner />}
      </div>
    );
  }
  return <RoleForm key={roleId ?? 'new'} role={role.data} />;
}

function RoleForm({ role }: { role?: Role }) {
  const navigate = useNavigate();
  const canManage = useCan()('roles.manage');
  const groups = useGroups();
  const create = useCreateRole();
  const update = useUpdateRole();
  const mutation = role ? update : create;

  const [name, setName] = useState(role?.name ?? '');
  const [description, setDescription] = useState(role?.description ?? '');
  const [permissions, setPermissions] = useState<string[]>(role?.permissions ?? []);
  const [groupIds, setGroupIds] = useState<string[]>(role?.group_ids ?? []);

  const isSystem = !!role?.is_system;

  const onSubmit = (e: FormEvent) => {
    e.preventDefault();
    // Built-in roles only take group bindings.
    const body: RoleInput = isSystem
      ? { group_ids: groupIds }
      : { name: name.trim(), description: description.trim(), permissions, group_ids: groupIds };
    if (role) {
      update.mutate({ id: role.id, body }, { onSuccess: (r) => toast.success(`Role ${r.name} saved.`) });
    } else {
      create.mutate(body, {
        onSuccess: (r) => {
          toast.success(`Role ${r.name} created.`);
          void navigate({ to: '/admin/roles' });
        },
      });
    }
  };

  const err = mutation.error;
  return (
    <form onSubmit={onSubmit}>
      <BackLink to="/admin/roles">Roles</BackLink>
      <PageHeader
        title={
          <span className="flex items-center gap-2">
            {role ? role.name : 'New role'}
            {isSystem && <Badge variant="info">Built-in</Badge>}
          </span>
        }
        description={
          !canManage
            ? 'Read-only: you do not have the roles.manage permission.'
            : isSystem
              ? 'A built-in role: its permissions are fixed. You can choose which groups get it.'
              : undefined
        }
      />
      <fieldset disabled={!canManage} className="flex min-w-0 flex-col gap-6">
        <Card>
          <CardHeader>
            <CardTitle>Details</CardTitle>
          </CardHeader>
          <CardContent className="grid gap-4">
            <FormField label="Name" htmlFor="role-name" error={fieldError(err, 'name')}>
              <Input
                id="role-name"
                required
                disabled={isSystem}
                value={name}
                onChange={(e) => setName(e.target.value)}
                data-testid="role-name"
              />
            </FormField>
            <FormField label="Description" htmlFor="role-description" error={fieldError(err, 'description')}>
              <Textarea
                id="role-description"
                rows={2}
                disabled={isSystem}
                value={description}
                onChange={(e) => setDescription(e.target.value)}
                data-testid="role-description"
              />
            </FormField>
          </CardContent>
        </Card>

        <div className="grid gap-6 lg:grid-cols-[3fr_2fr]">
          <PermissionsCard
            value={permissions}
            onChange={setPermissions}
            readOnly={isSystem}
            error={fieldError(err, 'permissions')}
          />
          <Card className="self-start">
            <CardHeader>
              <CardTitle>Groups</CardTitle>
              <CardDescription>Members of these groups get the role.</CardDescription>
            </CardHeader>
            <CardContent>
              <ErrorAlert error={groups.error} />
              <MultiSelect
                options={(groups.data ?? []).map((g) => ({
                  value: g.id,
                  label: g.name,
                  description: g.description || undefined,
                }))}
                value={groupIds}
                onChange={setGroupIds}
                disabled={!canManage}
                emptyText={groups.isPending ? 'Loading…' : 'No groups.'}
                data-testid="role-groups"
              />
            </CardContent>
          </Card>
        </div>

        <ErrorAlert error={err} />
      </fieldset>
      {canManage && (
        <FormFooter>
          <Button variant="outline" onClick={() => void navigate({ to: '/admin/roles' })}>
            Cancel
          </Button>
          <Button type="submit" loading={mutation.isPending} data-testid="save">
            {role ? 'Save' : 'Create role'}
          </Button>
        </FormFooter>
      )}
    </form>
  );
}

function groupByCategory(perms: Permission[]): [string, Permission[]][] {
  const map = new Map<string, Permission[]>();
  for (const p of perms) {
    const list = map.get(p.category) ?? [];
    list.push(p);
    map.set(p.category, list);
  }
  return [...map.entries()];
}

function PermissionsCard({
  value,
  onChange,
  readOnly,
  error,
}: {
  value: string[];
  onChange: (value: string[]) => void;
  readOnly: boolean;
  error?: string;
}) {
  const perms = usePermissions();
  const all = value.includes('*');
  const selected = new Set(value);

  const toggle = (key: string, on: boolean) => {
    const next = new Set(selected);
    if (on) next.add(key);
    else next.delete(key);
    onChange([...next]);
  };

  return (
    <Card>
      <CardHeader>
        <CardTitle>Permissions</CardTitle>
        <CardDescription>
          A “manage” permission does not include “view”: tick both for admins who change things.
        </CardDescription>
      </CardHeader>
      <CardContent className="flex flex-col gap-4" data-testid="role-permissions">
        <ErrorAlert error={perms.error} onRetry={() => void perms.refetch()} />
        <label className="flex items-start gap-2.5 rounded-lg border px-3 py-2.5">
          <Checkbox
            checked={all}
            disabled={readOnly}
            onChange={(e) => onChange(e.target.checked ? ['*'] : [])}
            data-testid="perm-*"
          />
          <span className="flex flex-col gap-0.5">
            <span className="text-sm font-medium">All permissions</span>
            <span className="text-xs text-muted-foreground">Full administrator, including permissions added later.</span>
          </span>
        </label>
        {groupByCategory(perms.data ?? []).map(([category, list]) => (
          <fieldset key={category} className="flex flex-col gap-1.5">
            <legend className="mb-1 text-xs font-semibold tracking-wide text-muted-foreground uppercase">
              {category}
            </legend>
            {list.map((p) => (
              <label key={p.key} className="flex items-start gap-2.5 px-1 py-1">
                <Checkbox
                  checked={all || selected.has(p.key)}
                  disabled={readOnly || all}
                  onChange={(e) => toggle(p.key, e.target.checked)}
                  data-testid={`perm-${p.key}`}
                />
                <span className="flex min-w-0 flex-col gap-0.5">
                  <span className="text-sm">
                    {p.label} <code className="text-xs text-muted-foreground">{p.key}</code>
                  </span>
                  {p.description && <span className="text-xs text-muted-foreground">{p.description}</span>}
                </span>
              </label>
            ))}
          </fieldset>
        ))}
        {error && <p className="text-xs text-destructive">{error}</p>}
      </CardContent>
    </Card>
  );
}
