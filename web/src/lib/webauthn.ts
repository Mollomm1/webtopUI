/*
 * WebAuthn glue between the browser API (ArrayBuffers) and the server's JSON
 * (go-webauthn, every binary field base64url-encoded without padding).
 */

export function base64urlToBuffer(value: string): ArrayBuffer {
  const b64 = value.replace(/-/g, '+').replace(/_/g, '/');
  const padded = b64 + '='.repeat((4 - (b64.length % 4)) % 4);
  const bin = atob(padded);
  const bytes = new Uint8Array(bin.length);
  for (let i = 0; i < bin.length; i++) bytes[i] = bin.charCodeAt(i);
  return bytes.buffer;
}

export function bufferToBase64url(buf: ArrayBuffer | ArrayBufferView): string {
  const bytes = buf instanceof ArrayBuffer ? new Uint8Array(buf) : new Uint8Array(buf.buffer, buf.byteOffset, buf.byteLength);
  let bin = '';
  for (let i = 0; i < bytes.length; i++) bin += String.fromCharCode(bytes[i]);
  return btoa(bin).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '');
}

export function webAuthnSupported(): boolean {
  return typeof window !== 'undefined' && !!window.PublicKeyCredential && !!navigator.credentials;
}

interface JsonDescriptor {
  id: string;
  type?: string;
  transports?: string[];
}

interface JsonPublicKey {
  challenge: string;
  user?: { id: string; name: string; displayName: string };
  allowCredentials?: JsonDescriptor[];
  excludeCredentials?: JsonDescriptor[];
  [key: string]: unknown;
}

/** go-webauthn wraps the options in `{publicKey: …}`; accept both shapes. */
function publicKeyOf(options: Record<string, unknown>): JsonPublicKey {
  const pk = (options.publicKey ?? options) as JsonPublicKey;
  if (!pk || typeof pk.challenge !== 'string') throw new Error('Invalid security key options from the server.');
  return pk;
}

function descriptors(list: JsonDescriptor[] | undefined): PublicKeyCredentialDescriptor[] | undefined {
  return list?.map((d) => ({
    type: 'public-key',
    id: base64urlToBuffer(d.id),
    transports: d.transports as AuthenticatorTransport[] | undefined,
  }));
}

export function toCreationOptions(options: Record<string, unknown>): PublicKeyCredentialCreationOptions {
  const pk = publicKeyOf(options);
  if (!pk.user) throw new Error('Invalid security key options from the server.');
  return {
    ...(pk as unknown as PublicKeyCredentialCreationOptions),
    challenge: base64urlToBuffer(pk.challenge),
    user: { ...pk.user, id: base64urlToBuffer(pk.user.id) },
    excludeCredentials: descriptors(pk.excludeCredentials),
  };
}

export function toRequestOptions(options: Record<string, unknown>): PublicKeyCredentialRequestOptions {
  const pk = publicKeyOf(options);
  return {
    ...(pk as unknown as PublicKeyCredentialRequestOptions),
    challenge: base64urlToBuffer(pk.challenge),
    allowCredentials: descriptors(pk.allowCredentials),
  };
}

/** Serialises a PublicKeyCredential (registration or assertion) for the server. */
export function credentialToJSON(cred: PublicKeyCredential): Record<string, unknown> {
  const r = cred.response;
  const response: Record<string, unknown> = { clientDataJSON: bufferToBase64url(r.clientDataJSON) };
  if ('attestationObject' in r) {
    const att = r as AuthenticatorAttestationResponse;
    response.attestationObject = bufferToBase64url(att.attestationObject);
    if (typeof att.getTransports === 'function') response.transports = att.getTransports();
  }
  if ('signature' in r) {
    const asr = r as AuthenticatorAssertionResponse;
    response.authenticatorData = bufferToBase64url(asr.authenticatorData);
    response.signature = bufferToBase64url(asr.signature);
    response.userHandle = asr.userHandle ? bufferToBase64url(asr.userHandle) : null;
  }
  return {
    id: cred.id,
    rawId: bufferToBase64url(cred.rawId),
    type: cred.type,
    response,
    clientExtensionResults: cred.getClientExtensionResults?.() ?? {},
    authenticatorAttachment: cred.authenticatorAttachment ?? undefined,
  };
}

/** Friendlier text for the DOMExceptions WebAuthn throws. */
export function webAuthnErrorMessage(err: unknown): string | null {
  if (err instanceof DOMException) {
    if (err.name === 'NotAllowedError') return 'The security key prompt was cancelled or timed out.';
    if (err.name === 'InvalidStateError') return 'This security key is already registered.';
    if (err.name === 'SecurityError') return 'Security keys need HTTPS and a matching domain.';
    return err.message || err.name;
  }
  return null;
}

/** navigator.credentials.get for an MFA challenge, serialised for /auth/mfa. */
export async function getAssertion(options: Record<string, unknown>): Promise<Record<string, unknown>> {
  const cred = await navigator.credentials.get({ publicKey: toRequestOptions(options) });
  if (!cred) throw new Error('No security key was used.');
  return credentialToJSON(cred as PublicKeyCredential);
}

/** navigator.credentials.create for a registration, serialised for the server. */
export async function createCredential(options: Record<string, unknown>): Promise<Record<string, unknown>> {
  const cred = await navigator.credentials.create({ publicKey: toCreationOptions(options) });
  if (!cred) throw new Error('No security key was registered.');
  return credentialToJSON(cred as PublicKeyCredential);
}
