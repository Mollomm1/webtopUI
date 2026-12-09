import { errorMessage, isApiError } from '@/api/errors';
import { Alert, AlertDescription, AlertTitle } from '@/components/ui/alert';
import { Button } from '@/components/ui/button';
import { NoHostRejections } from './NoHostRejections';

/** Inline error box for a failed query or mutation. Renders nothing without an error. */
export function ErrorAlert({
  error,
  title,
  onRetry,
  className,
  ...props
}: {
  error: unknown;
  title?: string;
  onRetry?: () => void;
  className?: string;
  'data-testid'?: string;
}) {
  if (!error) return null;
  return (
    <Alert variant="destructive" className={className} {...props}>
      {title && <AlertTitle>{title}</AlertTitle>}
      <AlertDescription className="text-foreground/90">
        {errorMessage(error)}
        {isApiError(error) && <NoHostRejections rejections={error.rejections} />}
        {onRetry && (
          <div className="mt-2">
            <Button size="sm" variant="outline" onClick={onRetry}>
              Retry
            </Button>
          </div>
        )}
      </AlertDescription>
    </Alert>
  );
}

export function FieldError({ message }: { message?: string }) {
  if (!message) return null;
  return <p className="text-xs text-destructive">{message}</p>;
}
