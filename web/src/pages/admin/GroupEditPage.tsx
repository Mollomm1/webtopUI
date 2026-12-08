import { Link, useNavigate, useParams } from '@tanstack/react-router';
import { useState, type FormEvent } from 'react';
import { useCreateGroup, useGroup, useSystemSettings, useUpdateGroup, useUsers, useWorkspaces } from '@/api/admin';
import { fieldError } from '@/api/errors';
import { useRoles } from '@/api/adminAccess';
import type { Group, GroupInput, PolicyValues, Role, SsoMapping } from '@/api/types';
import { BackLink } from '@/components/BackLink';
import { ErrorAlert } from '@/components/ErrorAlert';
import { FormField, SwitchField } from '@/components/FormField';
import { FormFooter } from '@/components/FormFooter';
import { MultiSelect } from '@/components/MultiSelect';
import { PageHeader } from '@/components/PageHeader';
import { PolicyEditor } from '@/components/PolicyEditor';
import { Badge } from '@/components/ui/badge';
import { Button } from '@/components/ui/button';
import { Card, CardContent, CardDescription, CardHeader, CardTitle } from '@/components/ui/card';
import { Input } from '@/components/ui/input';
import { FullPageSpinner } from '@/components/ui/spinner';
import { Switch } from '@/components/ui/switch';
import { Textarea } from '@/components/ui/textarea';
import { useCan } from '@/lib/auth';
import { toast } from '@/lib/toast';
import { SsoMappingsCard } from './group/SsoMappingsEditor';

export function GroupEditPage() {
  const { groupId } = useParams({ strict: false }) as { groupId?: string };
  const group = useGroup(groupId);

  if (groupId && !group.data) {
    return (
      <div>
        <BackLink to="/admin/groups">Groups</BackLink>
        {group.error ? <ErrorAlert error={group.error} onRetry={() => void group.refetch()} /> : <FullPageSpinner />}
      </div>
    );
  }
  return <GroupForm key={groupId ?? 'new'} group={group.data} />;
}

function GroupForm({ group }: { group?: Group }) {
  const navigate = useNavigate();
  const can = useCan();
  const canManage = can('groups.manage');
  const users = useUsers(can('users.view'));
  const roles = useRoles();
  const workspaces = useWorkspaces({ enabled: can('workspaces.view') });
  const system = useSystemSettings();
  const create = useCreateGroup();
  const update = useUpdateGroup();
  const mutation = group ? update : create;

  const [name, setName] = useState(group?.name ?? '');
  const [description, setDescription] = useState(group?.description ?? '');
  const [priority, setPriority] = useState(String(group?.priority ?? 100));
  const [autoAdd, setAutoAdd] = useState(group?.auto_add_users ?? false);
  const [memberIds, setMemberIds] = useState<string[]>(group?.member_ids ?? []);
  const [workspaceIds, setWorkspaceIds] = useState<string[]>(group?.workspace_ids ?? []);
  const [settings, setSettings] = useState<PolicyValues>(group?.settings ?? {});
  const [ssoMappings, setSsoMappings] = useState<SsoMapping[]>(group?.sso_mappings ?? []);

  const isSystem = !!group?.is_system;

  const onSubmit = (e: FormEvent) => {
    e.preventDefault();
    const body: GroupInput = {
      description: description.trim(),
      priority: Number(priority),
      auto_add_users: autoAdd,
      member_ids: memberIds,
      workspace_ids: workspaceIds,
      settings,
      sso_mappings: ssoMappings.map((m) => ({ provider_id: m.provider_id, value: m.value.trim() })),
    };
    if (!isSystem) body.name = name.trim();
    if (group) {
      update.mutate(
        { id: group.id, body },
        { onSuccess: (g) => toast.success(`Group ${g.name} saved.`) },
      );
    } else {
      create.mutate(body, {
        onSuccess: (g) => {
          toast.success(`Group ${g.name} created.`);
          void navigate({ to: '/admin/groups' });
        },
      });
    }
  };

  const err = mutation.error;
  return (
    <form onSubmit={onSubmit}>
      <BackLink to="/admin/groups">Groups</BackLink>
      <PageHeader
        title={
          <span className="flex items-center gap-2">
            {group ? group.name : 'New group'}
            {isSystem && <Badge variant="info">System</Badge>}
          </span>
        }
        description={
          [
            isSystem && 'The built-in group every user belongs to. It cannot be renamed or deleted.',
            !canManage && 'Read-only: you do not have the groups.manage permission.',
          ]
            .filter(Boolean)
            .join(' ') || undefined
        }
      />
      <fieldset disabled={!canManage} className="flex min-w-0 flex-col gap-6">
        <Card>
          <CardHeader>
            <CardTitle>Details</CardTitle>
          </CardHeader>
          <CardContent className="grid gap-4 sm:grid-cols-[1fr_10rem]">
            <FormField label="Name" htmlFor="group-name" error={fieldError(err, 'name')}>
              <Input
                id="group-name"
                required
                disabled={isSystem}
                value={name}
                onChange={(e) => setName(e.target.value)}
                data-testid="group-name"
              />
            </FormField>
            <FormField
              label="Priority"
              htmlFor="group-priority"
              hint="1–1000, lower wins"
              error={fieldError(err, 'priority')}
            >
              <Input
                id="group-priority"
                type="number"
                required
                min={1}
                max={1000}
                step={1}
                value={priority}
                onChange={(e) => setPriority(e.target.value)}
                data-testid="group-priority"
              />
            </FormField>
            <FormField
              label="Description"
              htmlFor="group-description"
              className="sm:col-span-2"
              error={fieldError(err, 'description')}
            >
              <Textarea
                id="group-description"
                rows={2}
                value={description}
                onChange={(e) => setDescription(e.target.value)}
                data-testid="group-description"
              />
            </FormField>
            <div className="sm:col-span-2">
              <SwitchField label="Add new users automatically" description="Every user created from now on joins this group.">
                <Switch checked={autoAdd} onCheckedChange={setAutoAdd} data-testid="group-auto-add" />
              </SwitchField>
            </div>
          </CardContent>
        </Card>

        <div className="grid gap-6 lg:grid-cols-2">
          <Card>
            <CardHeader>
              <CardTitle>Members</CardTitle>
              <CardDescription>Users in this group.</CardDescription>
            </CardHeader>
            <CardContent>
              <ErrorAlert error={users.error} />
              <MultiSelect
                options={(users.data ?? []).map((u) => ({
                  value: u.id,
                  label: u.username,
                  description: u.display_name || undefined,
                }))}
                value={memberIds}
                onChange={setMemberIds}
                emptyText={users.isPending ? 'Loading…' : 'No users.'}
                data-testid="group-members"
              />
            </CardContent>
          </Card>
          <Card>
            <CardHeader>
              <CardTitle>Workspaces</CardTitle>
              <CardDescription>Workspaces members may launch.</CardDescription>
            </CardHeader>
            <CardContent>
              <ErrorAlert error={workspaces.error} />
              <MultiSelect
                options={(workspaces.data ?? []).map((w) => ({
                  value: w.id,
                  label: w.name,
                  description: w.image,
                }))}
                value={workspaceIds}
                onChange={setWorkspaceIds}
                emptyText={workspaces.isPending ? 'Loading…' : 'No workspaces installed.'}
                data-testid="group-workspaces"
              />
            </CardContent>
          </Card>
        </div>

        <div className="grid gap-6 lg:grid-cols-2">
          <SsoMappingsCard value={ssoMappings} onChange={setSsoMappings} />
          <BoundRolesCard roleIds={group?.role_ids ?? []} roles={roles.data} />
        </div>

        <section className="flex flex-col gap-3">
          <div>
            <h2 className="text-lg font-semibold">Policies</h2>
            <p className="text-sm text-muted-foreground">
              Settings for members of this group. Unset values come from the system settings.
            </p>
          </div>
          <PolicyEditor
            scope="group"
            value={settings}
            onChange={setSettings}
            inherited={system.data?.values}
            inheritedFrom="system"
            disabled={!canManage}
          />
        </section>

        <ErrorAlert error={err} />
      </fieldset>
      {canManage && (
        <FormFooter>
          <Button variant="outline" onClick={() => void navigate({ to: '/admin/groups' })}>
            Cancel
          </Button>
          <Button type="submit" loading={mutation.isPending} data-testid="save">
            {group ? 'Save' : 'Create group'}
          </Button>
        </FormFooter>
      )}
    </form>
  );
}

function BoundRolesCard({ roleIds, roles }: { roleIds: string[]; roles?: Role[] }) {
  const bound = (roles ?? []).filter((r) => roleIds.includes(r.id));
  return (
    <Card>
      <CardHeader>
        <CardTitle>Roles</CardTitle>
        <CardDescription>Members get the permissions of these roles. Bind groups on the role page.</CardDescription>
      </CardHeader>
      <CardContent data-testid="group-roles">
        {bound.length === 0 ? (
          <p className="text-sm text-muted-foreground">No roles: members only use their workspaces.</p>
        ) : (
          <ul className="flex flex-col gap-2">
            {bound.map((r) => (
              <li key={r.id} className="flex items-center justify-between gap-2 rounded-lg border px-3 py-2">
                <div className="min-w-0">
                  <Link to="/admin/roles/$roleId" params={{ roleId: r.id }} className="font-medium hover:underline">
                    {r.name}
                  </Link>
                  {r.description && <div className="truncate text-xs text-muted-foreground">{r.description}</div>}
                </div>
                <Badge variant="secondary">
                  {r.permissions.includes('*') ? 'All permissions' : `${r.permissions.length} permissions`}
                </Badge>
              </li>
            ))}
          </ul>
        )}
      </CardContent>
    </Card>
  );
}
