import type { MfaChallenge, NoHostRejection } from './types';

/** Error thrown for every non-2xx API response (and for network failures, status 0). */
export class ApiError extends Error {
  readonly status: number;
  readonly code?: string;
  readonly fields?: Record<string, string>;
  /** The conflicting session, for `profile_in_use`. */
  readonly sessionId?: string;
  /** Second-factor challenge, for `mfa_required` on login. */
  readonly mfa?: MfaChallenge;
  /** Why each Docker host refused a launch, for `no_host`. */
  readonly rejections?: NoHostRejection[];
  /** False when the server sent no `{error}` body and `message` is a generic fallback. */
  readonly fromServer: boolean;

  constructor(
    status: number,
    message: string,
    code?: string,
    fields?: Record<string, string>,
    fromServer = true,
    sessionId?: string,
    mfa?: MfaChallenge,
    rejections?: NoHostRejection[],
  ) {
    super(message);
    this.name = 'ApiError';
    this.status = status;
    this.code = code;
    this.fields = fields;
    this.fromServer = fromServer;
    this.sessionId = sessionId;
    this.mfa = mfa;
    this.rejections = rejections;
  }
}

function isErrorBody(
  v: unknown,
): v is {
  error: string;
  code?: string;
  fields?: Record<string, string>;
  session_id?: string;
  mfa?: MfaChallenge;
  rejections?: NoHostRejection[];
} {
  return typeof v === 'object' && v !== null && typeof (v as { error?: unknown }).error === 'string';
}

export function toApiError(response: Response, body: unknown): ApiError {
  if (isErrorBody(body)) {
    return new ApiError(
      response.status,
      body.error,
      body.code,
      body.fields,
      true,
      body.session_id,
      body.mfa,
      Array.isArray(body.rejections) ? body.rejections : undefined,
    );
  }
  const fallback =
    response.status === 401
      ? 'Your session has expired. Please sign in again.'
      : response.status === 423
        ? 'Account locked after too many failed sign-in attempts. Try again later.'
        : response.status === 403
        ? 'You do not have permission to do that.'
        : response.status >= 500
          ? `Server error (${response.status}${response.statusText ? ` ${response.statusText}` : ''}).`
          : `Request failed (${response.status}${response.statusText ? ` ${response.statusText}` : ''}).`;
  return new ApiError(response.status, fallback, undefined, undefined, false);
}

/** Human-readable text for any thrown value. */
export function errorMessage(err: unknown): string {
  if (err instanceof ApiError) return err.message;
  if (err instanceof Error) return err.message;
  return String(err);
}

export function isApiError(err: unknown, status?: number, code?: string): err is ApiError {
  if (!(err instanceof ApiError)) return false;
  if (status !== undefined && err.status !== status) return false;
  if (code !== undefined && err.code !== code) return false;
  return true;
}

export function fieldError(err: unknown, field: string): string | undefined {
  return err instanceof ApiError ? err.fields?.[field] : undefined;
}
