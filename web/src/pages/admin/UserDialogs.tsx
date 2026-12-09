import { useState, type FormEvent } from 'react';
import { useCreateUser, useResetUserPassword, useUpdateUser } from '@/api/admin';
import { useInfo } from '@/api/auth';
import { useUserUsage } from '@/api/reports';
import { fieldError } from '@/api/errors';
import type { Group, User, UserRole } from '@/api/types';
import { ErrorAlert } from '@/components/ErrorAlert';
import { FormField, SwitchField } from '@/components/FormField';
import { fromPairs, KeyValueEditor, toPairs, type KeyValuePair } from '@/components/KeyValueEditor';
import { MultiSelect, type MultiSelectOption } from '@/components/MultiSelect';
import { UsageLimitList } from '@/components/UsageLimits';
import { Button } from '@/components/ui/button';
import { Dialog, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog';
import { Input } from '@/components/ui/input';
import { Select } from '@/components/ui/select';
import { Spinner } from '@/components/ui/spinner';
import { Switch } from '@/components/ui/switch';
import { toast } from '@/lib/toast';

function groupOptions(groups: Group[], lockAutoAdd: boolean): MultiSelectOption[] {
  return groups.map((g) => ({
    value: g.id,
    label: g.name,
    description: lockAutoAdd && g.auto_add_users ? 'Every new user joins this group' : g.description || undefined,
    locked: lockAutoAdd && g.auto_add_users,
  }));
}

function usePasswordMinLength() {
  return useInfo().data?.password_min_length ?? 0;
}

function RoleSelect({ id, value, onChange }: { id: string; value: UserRole; onChange: (r: UserRole) => void }) {
  return (
    <Select id={id} value={value} onChange={(e) => onChange(e.target.value as UserRole)} data-testid="user-role">
      <option value="user">User</option>
      <option value="admin">Administrator</option>
    </Select>
  );
}

function AttributesField({
  value,
  onChange,
  error,
}: {
  value: KeyValuePair[];
  onChange: (v: KeyValuePair[]) => void;
  error?: string;
}) {
  return (
    <FormField
      label="Attributes"
      hint="Free-form values usable as {attr:NAME} in mappings. SSO and LDAP logins may overwrite mapped attributes."
      error={error}
    >
      <KeyValueEditor
        value={value}
        onChange={onChange}
        keyPlaceholder="Name"
        valuePlaceholder="Value"
        addLabel="Add attribute"
        data-testid="user-attributes"
      />
    </FormField>
  );
}

/* ---------------- Create ---------------- */

export function CreateUserDialog({
  open,
  onOpenChange,
  groups,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  groups: Group[];
}) {
  return (
    <Dialog open={open} onOpenChange={onOpenChange} className="max-w-xl">
      <DialogHeader>
        <DialogTitle>New user</DialogTitle>
        <DialogDescription>Create a local account.</DialogDescription>
      </DialogHeader>
      <CreateUserForm groups={groups} onDone={() => onOpenChange(false)} />
    </Dialog>
  );
}

function CreateUserForm({ groups, onDone }: { groups: Group[]; onDone: () => void }) {
  const create = useCreateUser();
  const minLength = usePasswordMinLength();
  const [username, setUsername] = useState('');
  const [displayName, setDisplayName] = useState('');
  const [email, setEmail] = useState('');
  const [password, setPassword] = useState('');
  const [role, setRole] = useState<UserRole>('user');
  const [groupIds, setGroupIds] = useState<string[]>([]);
  const [mustChange, setMustChange] = useState(true);
  const [attributes, setAttributes] = useState<KeyValuePair[]>([]);

  const onSubmit = (e: FormEvent) => {
    e.preventDefault();
    create.mutate(
      {
        username: username.trim(),
        password,
        display_name: displayName.trim(),
        email: email.trim(),
        role,
        must_change_password: mustChange,
        group_ids: groupIds,
        attributes: fromPairs(attributes),
      },
      {
        onSuccess: (u) => {
          toast.success(`User ${u.username} created.`);
          onDone();
        },
      },
    );
  };

  const err = create.error;
  return (
    <form className="flex flex-col gap-4" onSubmit={onSubmit}>
      <div className="grid gap-4 sm:grid-cols-2">
        <FormField label="Username" htmlFor="user-username" error={fieldError(err, 'username')}>
          <Input
            id="user-username"
            required
            autoFocus
            autoComplete="off"
            autoCapitalize="none"
            spellCheck={false}
            pattern="[a-zA-Z0-9][a-zA-Z0-9._@\-]{0,63}"
            title="Letters, digits and . _ @ - (must start with a letter or digit)"
            value={username}
            onChange={(e) => setUsername(e.target.value)}
            data-testid="user-username"
          />
        </FormField>
        <FormField label="Display name" htmlFor="user-display-name" error={fieldError(err, 'display_name')}>
          <Input
            id="user-display-name"
            value={displayName}
            onChange={(e) => setDisplayName(e.target.value)}
            data-testid="user-display-name"
          />
        </FormField>
        <FormField label="Email" htmlFor="user-email" error={fieldError(err, 'email')}>
          <Input
            id="user-email"
            type="email"
            value={email}
            onChange={(e) => setEmail(e.target.value)}
            data-testid="user-email"
          />
        </FormField>
        <FormField label="Role" htmlFor="user-role" error={fieldError(err, 'role')}>
          <RoleSelect id="user-role" value={role} onChange={setRole} />
        </FormField>
        <FormField
          label="Password"
          htmlFor="user-password"
          className="sm:col-span-2"
          hint={minLength ? `At least ${minLength} characters.` : undefined}
          error={fieldError(err, 'password')}
        >
          <Input
            id="user-password"
            type="password"
            required
            minLength={minLength || undefined}
            autoComplete="new-password"
            value={password}
            onChange={(e) => setPassword(e.target.value)}
            data-testid="user-password"
          />
        </FormField>
      </div>
      <SwitchField label="Must change password" description="Ask for a new password at first sign-in.">
        <Switch checked={mustChange} onCheckedChange={setMustChange} data-testid="user-must-change" />
      </SwitchField>
      <FormField label="Groups" error={fieldError(err, 'group_ids')}>
        <MultiSelect options={groupOptions(groups, true)} value={groupIds} onChange={setGroupIds} data-testid="user-groups" />
      </FormField>
      <AttributesField value={attributes} onChange={setAttributes} error={fieldError(err, 'attributes')} />
      <ErrorAlert error={err} />
      <DialogFooter className="mt-2">
        <Button variant="outline" onClick={onDone}>
          Cancel
        </Button>
        <Button type="submit" loading={create.isPending} data-testid="save">
          Create user
        </Button>
      </DialogFooter>
    </form>
  );
}

/* ---------------- Edit ---------------- */

export function EditUserDialog({
  user,
  onOpenChange,
  groups,
  isSelf,
}: {
  user: User | null;
  onOpenChange: (open: boolean) => void;
  groups: Group[];
  isSelf: boolean;
}) {
  return (
    <Dialog open={!!user} onOpenChange={onOpenChange} className="max-w-xl">
      {user && (
        <>
          <DialogHeader>
            <DialogTitle>Edit {user.username}</DialogTitle>
          </DialogHeader>
          <EditUserForm user={user} groups={groups} isSelf={isSelf} onDone={() => onOpenChange(false)} />
        </>
      )}
    </Dialog>
  );
}

function EditUserForm({ user, groups, isSelf, onDone }: { user: User; groups: Group[]; isSelf: boolean; onDone: () => void }) {
  const update = useUpdateUser();
  const [displayName, setDisplayName] = useState(user.display_name);
  const [email, setEmail] = useState(user.email);
  const [role, setRole] = useState<UserRole>(user.role);
  const [disabled, setDisabled] = useState(user.disabled);
  const [mustChange, setMustChange] = useState(user.must_change_password);
  const [groupIds, setGroupIds] = useState<string[]>(user.group_ids);
  const [attributes, setAttributes] = useState<KeyValuePair[]>(() => toPairs(user.attributes));

  const onSubmit = (e: FormEvent) => {
    e.preventDefault();
    update.mutate(
      {
        id: user.id,
        body: {
          display_name: displayName.trim(),
          email: email.trim(),
          role,
          disabled,
          must_change_password: mustChange,
          group_ids: groupIds,
          attributes: fromPairs(attributes),
        },
      },
      {
        onSuccess: () => {
          toast.success(`User ${user.username} saved.`);
          onDone();
        },
      },
    );
  };

  const err = update.error;
  return (
    <form className="flex flex-col gap-4" onSubmit={onSubmit}>
      <div className="grid gap-4 sm:grid-cols-2">
        <FormField label="Display name" htmlFor="user-display-name" error={fieldError(err, 'display_name')}>
          <Input
            id="user-display-name"
            autoFocus
            value={displayName}
            onChange={(e) => setDisplayName(e.target.value)}
            data-testid="user-display-name"
          />
        </FormField>
        <FormField label="Email" htmlFor="user-email" error={fieldError(err, 'email')}>
          <Input id="user-email" type="email" value={email} onChange={(e) => setEmail(e.target.value)} data-testid="user-email" />
        </FormField>
        <FormField
          label="Role"
          htmlFor="user-role"
          error={fieldError(err, 'role')}
          hint={isSelf ? 'You cannot remove your own admin role.' : undefined}
        >
          {isSelf ? (
            <Input id="user-role" value="Administrator" disabled />
          ) : (
            <RoleSelect id="user-role" value={role} onChange={setRole} />
          )}
        </FormField>
      </div>
      <SwitchField label="Disabled" description={isSelf ? 'You cannot disable yourself.' : 'Disabled users cannot sign in.'}>
        <Switch checked={disabled} onCheckedChange={setDisabled} disabled={isSelf} data-testid="user-disabled" />
      </SwitchField>
      {user.realm === 'local' && (
        <SwitchField label="Must change password" description="Ask for a new password at next sign-in.">
          <Switch checked={mustChange} onCheckedChange={setMustChange} data-testid="user-must-change" />
        </SwitchField>
      )}
      <FormField label="Groups" error={fieldError(err, 'group_ids')}>
        <MultiSelect options={groupOptions(groups, false)} value={groupIds} onChange={setGroupIds} data-testid="user-groups" />
      </FormField>
      <AttributesField value={attributes} onChange={setAttributes} error={fieldError(err, 'attributes')} />
      <ErrorAlert error={err} />
      <DialogFooter className="mt-2">
        <Button variant="outline" onClick={onDone}>
          Cancel
        </Button>
        <Button type="submit" loading={update.isPending} data-testid="save">
          Save
        </Button>
      </DialogFooter>
    </form>
  );
}

/* ---------------- Reset password ---------------- */

export function ResetPasswordDialog({ user, onOpenChange }: { user: User | null; onOpenChange: (open: boolean) => void }) {
  return (
    <Dialog open={!!user} onOpenChange={onOpenChange}>
      {user && (
        <>
          <DialogHeader>
            <DialogTitle>Reset password for {user.username}</DialogTitle>
            <DialogDescription>The user is signed out everywhere.</DialogDescription>
          </DialogHeader>
          <ResetPasswordForm user={user} onDone={() => onOpenChange(false)} />
        </>
      )}
    </Dialog>
  );
}

function ResetPasswordForm({ user, onDone }: { user: User; onDone: () => void }) {
  const reset = useResetUserPassword();
  const minLength = usePasswordMinLength();
  const [password, setPassword] = useState('');
  const [confirm, setConfirm] = useState('');
  const [mustChange, setMustChange] = useState(true);
  const [localError, setLocalError] = useState<string | null>(null);

  const onSubmit = (e: FormEvent) => {
    e.preventDefault();
    setLocalError(null);
    if (password !== confirm) return setLocalError('The passwords do not match.');
    reset.mutate(
      { id: user.id, password, must_change_password: mustChange },
      {
        onSuccess: () => {
          toast.success(`Password of ${user.username} reset.`);
          onDone();
        },
      },
    );
  };

  return (
    <form className="flex flex-col gap-4" onSubmit={onSubmit}>
      <FormField
        label="New password"
        htmlFor="reset-password"
        hint={minLength ? `At least ${minLength} characters.` : undefined}
        error={fieldError(reset.error, 'password')}
      >
        <Input
          id="reset-password"
          type="password"
          required
          autoFocus
          minLength={minLength || undefined}
          autoComplete="new-password"
          value={password}
          onChange={(e) => setPassword(e.target.value)}
          data-testid="reset-password"
        />
      </FormField>
      <FormField label="Confirm password" htmlFor="reset-password-confirm">
        <Input
          id="reset-password-confirm"
          type="password"
          required
          autoComplete="new-password"
          value={confirm}
          onChange={(e) => setConfirm(e.target.value)}
          data-testid="reset-password-confirm"
        />
      </FormField>
      <SwitchField label="Must change password" description="Ask for a new password at next sign-in.">
        <Switch checked={mustChange} onCheckedChange={setMustChange} />
      </SwitchField>
      {localError ? <ErrorAlert error={new Error(localError)} /> : <ErrorAlert error={reset.error} />}
      <DialogFooter className="mt-2">
        <Button variant="outline" onClick={onDone}>
          Cancel
        </Button>
        <Button type="submit" loading={reset.isPending} data-testid="save">
          Reset password
        </Button>
      </DialogFooter>
    </form>
  );
}

/* ---------------- Usage ---------------- */

/** A user's running time against their usage limits. */
export function UserUsageDialog({ user, onOpenChange }: { user: User | null; onOpenChange: (open: boolean) => void }) {
  return (
    <Dialog open={!!user} onOpenChange={onOpenChange}>
      {user && (
        <>
          <DialogHeader>
            <DialogTitle>Usage of {user.username}</DialogTitle>
            <DialogDescription>
              Running time against the usage limits of their groups (Settings, group policies: Usage limits).
            </DialogDescription>
          </DialogHeader>
          <UserUsageBody userId={user.id} />
          <DialogFooter>
            <Button variant="outline" onClick={() => onOpenChange(false)}>
              Close
            </Button>
          </DialogFooter>
        </>
      )}
    </Dialog>
  );
}

function UserUsageBody({ userId }: { userId: string }) {
  const usage = useUserUsage(userId);
  if (usage.error) return <ErrorAlert error={usage.error} onRetry={() => void usage.refetch()} />;
  if (!usage.data) return <Spinner label="Loading usage…" />;
  return (
    <div data-testid="user-usage">
      {!usage.data.limits.some((l) => l.limit_seconds > 0) && (
        <p className="mb-3 text-sm text-muted-foreground">No usage limit applies to this user.</p>
      )}
      <UsageLimitList usage={usage.data} all />
    </div>
  );
}
