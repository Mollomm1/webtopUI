import { Link } from '@tanstack/react-router';
import { Check, Circle, Loader2, X } from 'lucide-react';
import { useState, type FormEvent } from 'react';
import { useCommitSession, useImageJob } from '@/api/admin';
import { fieldError } from '@/api/errors';
import type { CommitRequest, ImageJob, Session } from '@/api/types';
import { ErrorAlert } from '@/components/ErrorAlert';
import { FormField, SwitchField } from '@/components/FormField';
import { Alert, AlertDescription, AlertTitle } from '@/components/ui/alert';
import { Button, buttonVariants } from '@/components/ui/button';
import { Dialog, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from '@/components/ui/dialog';
import { Input } from '@/components/ui/input';
import { Spinner } from '@/components/ui/spinner';
import { Switch } from '@/components/ui/switch';
import { cn } from '@/lib/utils';

/** Docker repository name from a workspace name ("Dev Desktop" → "dev-desktop"). */
function slug(name: string): string {
  return (
    name
      .toLowerCase()
      .replace(/[^a-z0-9]+/g, '-')
      .replace(/^-+|-+$/g, '')
      .slice(0, 48) || 'session'
  );
}

function today(): string {
  const d = new Date();
  const pad = (n: number) => String(n).padStart(2, '0');
  return `${d.getFullYear()}-${pad(d.getMonth() + 1)}-${pad(d.getDate())}`;
}

/** Saves a session's container as an image (docker commit), optionally pushes it and adds a workspace. */
export function SaveAsImageDialog({
  session,
  open,
  onOpenChange,
}: {
  session: Session;
  open: boolean;
  onOpenChange: (open: boolean) => void;
}) {
  const [job, setJob] = useState<{ id: string; request: CommitRequest } | null>(null);
  const close = () => {
    setJob(null);
    onOpenChange(false);
  };
  return (
    <Dialog open={open} onOpenChange={(o) => !o && close()} className="max-w-xl">
      {job ? (
        <JobProgress jobId={job.id} request={job.request} onClose={close} />
      ) : (
        <CommitForm session={session} onStarted={(j, request) => setJob({ id: j.id, request })} onCancel={close} />
      )}
    </Dialog>
  );
}

function CommitForm({
  session,
  onStarted,
  onCancel,
}: {
  session: Session;
  onStarted: (job: ImageJob, request: CommitRequest) => void;
  onCancel: () => void;
}) {
  const commit = useCommitSession();
  const [image, setImage] = useState(() => `webtopui/${slug(session.workspace_name)}:${today()}`);
  const [push, setPush] = useState(false);
  const [username, setUsername] = useState('');
  const [password, setPassword] = useState('');
  const [createWorkspace, setCreateWorkspace] = useState(true);
  const [workspaceName, setWorkspaceName] = useState(() => `${session.workspace_name} (saved ${today()})`);

  const onSubmit = (e: FormEvent) => {
    e.preventDefault();
    const body: CommitRequest = { image: image.trim(), push, create_workspace: createWorkspace };
    if (push && username.trim()) {
      body.registry_username = username.trim();
      body.registry_password = password;
    }
    if (createWorkspace) body.workspace_name = workspaceName.trim();
    commit.mutate({ id: session.id, body }, { onSuccess: (j) => onStarted(j, body) });
  };

  const err = commit.error;
  return (
    <form onSubmit={onSubmit} data-testid="commit-form">
      <DialogHeader>
        <DialogTitle>Save as image</DialogTitle>
        <DialogDescription>
          Save the container of {session.username}’s {session.workspace_name} session as a new image.
        </DialogDescription>
      </DialogHeader>
      <div className="flex flex-col gap-4">
        <Alert variant="info">
          <AlertTitle>What the image contains</AlertTitle>
          <AlertDescription>
            <p>
              Included: the container’s files as they are now, including software the user installed and files they
              created or changed outside mounted volumes.
            </p>
            <p>
              Left out: mounted volumes (persistent profile, mappings), running programs, and webtopUI’s own files and
              the session’s credentials, which are removed. Anyone who can launch the image sees what the user left in
              it.
            </p>
          </AlertDescription>
        </Alert>
        <FormField
          label="Image reference"
          htmlFor="commit-image"
          hint="Repository and tag, e.g. registry.example.com/team/dev-desktop:2026-12. To push, include the registry."
          error={fieldError(err, 'image')}
        >
          <Input
            id="commit-image"
            required
            autoFocus
            spellCheck={false}
            autoCapitalize="none"
            className="font-mono"
            value={image}
            onChange={(e) => setImage(e.target.value)}
            data-testid="commit-image"
          />
        </FormField>
        <SwitchField label="Push to the registry" description="Upload the image so other Docker hosts can pull it.">
          <Switch checked={push} onCheckedChange={setPush} data-testid="commit-push" />
        </SwitchField>
        {push && (
          <div className="grid gap-4 sm:grid-cols-2">
            <FormField
              label="Registry username"
              htmlFor="commit-username"
              hint="Empty: the Docker host’s own credentials."
              error={fieldError(err, 'registry_username')}
            >
              <Input
                id="commit-username"
                autoComplete="off"
                value={username}
                onChange={(e) => setUsername(e.target.value)}
                data-testid="commit-username"
              />
            </FormField>
            <FormField label="Password or token" htmlFor="commit-password" error={fieldError(err, 'registry_password')}>
              <Input
                id="commit-password"
                type="password"
                autoComplete="new-password"
                disabled={!username.trim()}
                value={password}
                onChange={(e) => setPassword(e.target.value)}
                data-testid="commit-password"
              />
            </FormField>
          </div>
        )}
        <SwitchField
          label="Create a workspace"
          description="Add a workspace that launches the new image, copied from this session’s workspace."
        >
          <Switch checked={createWorkspace} onCheckedChange={setCreateWorkspace} data-testid="commit-create-workspace" />
        </SwitchField>
        {createWorkspace && (
          <FormField label="Workspace name" htmlFor="commit-workspace-name" error={fieldError(err, 'workspace_name')}>
            <Input
              id="commit-workspace-name"
              required
              value={workspaceName}
              onChange={(e) => setWorkspaceName(e.target.value)}
              data-testid="commit-workspace-name"
            />
          </FormField>
        )}
        <ErrorAlert error={err} />
      </div>
      <DialogFooter>
        <Button variant="outline" onClick={onCancel}>
          Cancel
        </Button>
        <Button type="submit" loading={commit.isPending} data-testid="commit-submit">
          Save image
        </Button>
      </DialogFooter>
    </form>
  );
}

const STEP_LABELS: Record<string, string> = {
  committing: 'Saving the container',
  cleaning: 'Removing webtopUI files and credentials',
  pushing: 'Pushing to the registry',
  'creating workspace': 'Creating the workspace',
  done: 'Done',
};

function JobProgress({ jobId, request, onClose }: { jobId: string; request: CommitRequest; onClose: () => void }) {
  const job = useImageJob(jobId);
  const j = job.data;
  const steps = [
    'committing',
    'cleaning',
    ...(request.push ? ['pushing'] : []),
    ...(request.create_workspace ? ['creating workspace'] : []),
  ];
  const current = j ? (j.state === 'done' ? steps.length : Math.max(0, steps.indexOf(j.step))) : 0;

  return (
    <div data-testid="commit-progress" data-state={j?.state ?? 'running'}>
      <DialogHeader>
        <DialogTitle>Saving {request.image}</DialogTitle>
        <DialogDescription>
          {j?.state === 'done'
            ? 'The image is ready.'
            : j?.state === 'failed'
              ? 'Saving the image failed.'
              : 'This can take a few minutes for large sessions. You can close this dialog; the job continues.'}
        </DialogDescription>
      </DialogHeader>
      {!j && !job.error && <Spinner label="Starting…" />}
      <ErrorAlert error={job.error} onRetry={() => void job.refetch()} />
      {j && (
        <ol className="flex flex-col gap-2.5 py-2">
          {steps.map((step, i) => {
            const failed = j.state === 'failed' && i === current;
            const done = i < current;
            const active = j.state === 'running' && i === current;
            return (
              <li key={step} className="flex items-center gap-3 text-sm" data-testid="commit-step" data-step={step}>
                <span
                  className={cn(
                    'flex size-5 items-center justify-center rounded-full border',
                    done && 'border-success bg-success text-white',
                    active && 'border-primary text-primary',
                    failed && 'border-destructive bg-destructive text-white',
                    !done && !active && !failed && 'text-muted-foreground/50',
                  )}
                >
                  {done ? (
                    <Check className="size-3" />
                  ) : failed ? (
                    <X className="size-3" />
                  ) : active ? (
                    <Loader2 className="size-3 animate-spin" />
                  ) : (
                    <Circle className="size-2 fill-current" />
                  )}
                </span>
                <span className={cn(active ? 'font-medium' : done ? 'text-foreground' : 'text-muted-foreground')}>
                  {STEP_LABELS[step] ?? step}
                </span>
              </li>
            );
          })}
        </ol>
      )}
      {j?.state === 'failed' && (
        <Alert variant="destructive">
          <AlertTitle>The image was not saved</AlertTitle>
          <AlertDescription className="text-foreground/90">{j.error || 'No details were reported.'}</AlertDescription>
        </Alert>
      )}
      {j?.state === 'done' && (
        <Alert variant="success" data-testid="commit-done">
          <AlertTitle>{j.image}</AlertTitle>
          <AlertDescription>
            {j.image_id && <code className="text-xs break-all">{j.image_id}</code>}
            {request.push && <p>Pushed to its registry.</p>}
          </AlertDescription>
        </Alert>
      )}
      <DialogFooter>
        {j?.state === 'done' && j.workspace_id && (
          <Link
            to="/admin/workspaces/$workspaceId"
            params={{ workspaceId: j.workspace_id }}
            className={buttonVariants({ variant: 'outline' })}
            onClick={onClose}
            data-testid="commit-workspace-link"
          >
            Open the new workspace
          </Link>
        )}
        <Button onClick={onClose}>{j?.state === 'running' || !j ? 'Close (keeps running)' : 'Close'}</Button>
      </DialogFooter>
    </div>
  );
}
