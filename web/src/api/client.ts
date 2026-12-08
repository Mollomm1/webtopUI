import createClient, { type Middleware } from 'openapi-fetch';
import { ApiError, toApiError } from './errors';
import type { paths } from './schema';

/*
 * CSRF token from /auth/login, /auth/me or /setup. Kept in memory only and sent
 * as X-CSRF-Token on every state-changing request.
 */
let csrfToken: string | null = null;

export function setCsrfToken(token: string | null): void {
  csrfToken = token;
}

let unauthorizedHandler: () => void = () => {};

/** Called whenever an API call answers 401 (the login session is gone). */
export function setUnauthorizedHandler(fn: () => void): void {
  unauthorizedHandler = fn;
}

const SAFE_METHODS = new Set(['GET', 'HEAD', 'OPTIONS']);

// On these endpoints 401 means "wrong credentials" (or "log in first"), not "signed out".
const CREDENTIAL_PATHS = new Set([
  '/auth/login',
  '/auth/mfa',
  '/auth/password',
  '/setup',
  '/shares/redeem',
  '/account/mfa/totp/enable',
  '/account/mfa/totp/disable',
]);

const authMiddleware: Middleware = {
  onRequest({ request }) {
    if (csrfToken && !SAFE_METHODS.has(request.method.toUpperCase())) {
      request.headers.set('X-CSRF-Token', csrfToken);
    }
    return request;
  },
  onResponse({ response, schemaPath }) {
    if (response.status === 401 && !CREDENTIAL_PATHS.has(schemaPath)) {
      unauthorizedHandler();
    }
    return undefined;
  },
};

export const api = createClient<paths>({ baseUrl: '/api/v1', credentials: 'same-origin' });
api.use(authMiddleware);

type ApiResult<T> = { data?: T; error?: unknown; response: Response };

/** Returns the body of a successful response or throws an ApiError. */
export function unwrapResult<T>(result: ApiResult<T>): T {
  if (!result.response.ok) throw toApiError(result.response, result.error);
  return result.data as T;
}

async function settle<T>(promise: Promise<ApiResult<T>>): Promise<ApiResult<T>> {
  try {
    return await promise;
  } catch (err) {
    if (err instanceof DOMException && err.name === 'AbortError') throw err;
    throw new ApiError(0, 'Cannot reach the server. Check your connection and try again.', undefined, undefined, false);
  }
}

/** Awaits an openapi-fetch call and returns its data or throws an ApiError. */
export async function unwrap<T>(promise: Promise<ApiResult<T>>): Promise<T> {
  return unwrapResult(await settle(promise));
}

/** Like unwrap, for endpoints that answer 204 No Content. */
export async function unwrapVoid(promise: Promise<ApiResult<unknown>>): Promise<void> {
  unwrapResult(await settle(promise));
}

export { settle as settleApiCall };
