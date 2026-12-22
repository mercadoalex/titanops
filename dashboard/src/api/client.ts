// Client for the gateway /v1 API.
//
// The paths, parameters and types come from the table generated from api/openapi/titanops-v1.yaml
// (generated/titanops-v1.ts). This file adds the rules that the spec cannot generate:
//
//   - the bearer token comes from sessionStorage (auth.ts) and goes only in the Authorization header,
//     never in a URL; no cookies are sent (credentials: 'omit');
//   - every unsafe call carries an Idempotency-Key that the caller creates once per confirmed intent;
//   - approve refuses to leave without the ETag the human reviewed (the gateway answers 428 otherwise);
//   - errors are problem+json mapped to ApiError, with plain-text messages;
//   - nothing is retried. A 429, or a 503, starts a cooldown during which every call fails at once
//     without touching the network.

import { clearToken, getToken } from './auth';
import {
  operations,
  type OperationBody,
  type OperationId,
  type OperationPathParams,
  type OperationQuery,
  type OperationResponse,
  type Problem,
} from './generated/titanops-v1';

export type { Problem } from './generated/titanops-v1';

const COOLDOWN_CAP_MS = 300_000;
const DEFAULT_429_S = 1;
const DEFAULT_503_S = 30;

/** An error from the gateway, or a synthetic one raised before or instead of a response. */
export class ApiError extends Error {
  /** HTTP status, or 0 when no request was made or no response arrived. */
  readonly status: number;
  /** Problem.code, or a synthetic code: network_error, unexpected_response, invalid_argument, rate_limited... */
  readonly code: string;
  readonly problem?: Problem;
  readonly requestId?: string;
  readonly retryAfterSeconds?: number;

  constructor(init: {
    status: number;
    code: string;
    message: string;
    problem?: Problem;
    requestId?: string;
    retryAfterSeconds?: number;
  }) {
    super(init.message);
    this.name = 'ApiError';
    this.status = init.status;
    this.code = init.code;
    this.problem = init.problem;
    this.requestId = init.requestId;
    this.retryAfterSeconds = init.retryAfterSeconds;
  }
}

// ---- Cooldown (no retry storms) -------------------------------------------------------------

let cooldownUntil = 0;
let cooldownStatus = 429;

/** Milliseconds left of the cooldown that a 429 or a 503 started, 0 when none is active. */
export function cooldownRemainingMs(): number {
  return Math.max(0, cooldownUntil - Date.now());
}

function startCooldown(status: number, seconds: number): void {
  const ms = Math.min(Math.max(seconds, 0) * 1000, COOLDOWN_CAP_MS);
  cooldownUntil = Math.max(cooldownUntil, Date.now() + ms);
  cooldownStatus = status;
}

/** Test only: clear the module-level state. */
export function resetClientStateForTests(): void {
  cooldownUntil = 0;
  cooldownStatus = 429;
}

// ---- Messages ---------------------------------------------------------------------------------

function userMessage(status: number, code: string, retryAfter: number | undefined, problem?: Problem): string {
  switch (status) {
    case 401:
      return 'Your session is not valid. Sign in again.';
    case 403: {
      const scope = problem?.required_scope;
      const suffix = scope && /^[a-z]+:[a-z]+$/.test(scope) ? ` Required scope: ${scope}.` : '';
      return 'Your role does not allow this action.' + suffix;
    }
    case 404:
      return 'Not found.';
    case 409:
      return code === 'state_conflict'
        ? 'This action was already decided. Reload to see its current state.'
        : 'This request conflicts with an earlier one. Reload and try again.';
    case 412:
      return 'The action changed since you opened it. Review it again.';
    case 428:
      return 'The action must be reviewed again before you can decide it.';
    case 429:
      return `Too many requests. Try again in ${retryAfter ?? DEFAULT_429_S} s.`;
    case 503:
      return code === 'pagination_unavailable'
        ? 'Listing is unavailable: the gateway has no cursor key configured.'
        : 'The gateway is not ready. Try again later.';
    case 400:
    case 413:
    case 415:
    case 422:
      return 'The gateway rejected the request.';
    default:
      return `API error ${status}.`;
  }
}

// ---- Request building -------------------------------------------------------------------------

interface QuerySpec {
  type: string;
  array?: boolean;
}
type Need = 'required' | 'optional' | 'none';
interface OpSpec {
  method: string;
  path: string;
  pathParams: Record<string, { pattern?: string }>;
  query: Record<string, QuerySpec>;
  idempotencyKey: Need;
  ifMatch: Need;
  ifNoneMatch: boolean;
  paginated: boolean;
  hasBody: boolean;
  etag: boolean;
  notModified: boolean;
}

const IDEMPOTENCY_KEY = /^[A-Za-z0-9_-]{16,64}$/;
const CREDENTIAL_KEY = /token|authorization|api[_-]?key|secret|password|credential/i;

function invalid(message: string, code = 'invalid_argument'): ApiError {
  return new ApiError({ status: 0, code, message });
}

/**
 * Refuse a URL that carries a credential: a query key that looks like one, or the bearer token itself
 * anywhere in the URL. Exported for the tests.
 */
export function assertNoCredentialsInUrl(url: string, token: string | null): void {
  const q = url.indexOf('?');
  if (q >= 0) {
    const params = new URLSearchParams(url.slice(q + 1));
    for (const key of params.keys()) {
      if (CREDENTIAL_KEY.test(key)) throw invalid(`Refusing to put "${key}" in a URL.`);
    }
  }
  if (token && url.includes(token)) throw invalid('Refusing to put the token in a URL.');
}

function buildPath(spec: OpSpec, params: Record<string, string> | undefined): string {
  return spec.path.replace(/\{([^}]+)\}/g, (_m, name: string) => {
    const rule = spec.pathParams[name];
    const value = params?.[name];
    if (!rule || typeof value !== 'string' || value === '') throw invalid(`Missing path parameter ${name}.`);
    // "." and ".." would be resolved by the URL parser into another path.
    if (value === '.' || value === '..') throw invalid(`Invalid path parameter ${name}.`);
    if (rule.pattern && !new RegExp(rule.pattern).test(value)) throw invalid(`Invalid path parameter ${name}.`);
    return encodeURIComponent(value);
  });
}

function buildQuery(spec: OpSpec, query: Record<string, unknown> | undefined): string {
  const out = new URLSearchParams();
  for (const [name, value] of Object.entries(query ?? {})) {
    if (value === undefined) continue;
    const rule = spec.query[name];
    if (!rule) throw invalid(`Unknown query parameter ${name}.`);
    const values = Array.isArray(value) ? value : [value];
    if (Array.isArray(value) && !rule.array) throw invalid(`Query parameter ${name} is not a list.`);
    for (const v of values) {
      if (rule.type === 'integer' && !(typeof v === 'number' && Number.isInteger(v))) {
        throw invalid(`Query parameter ${name} must be an integer.`);
      }
      out.append(name, String(v));
    }
  }
  const s = out.toString();
  return s ? `?${s}` : '';
}

/** A fresh Idempotency-Key. Create one per user-confirmed intent and reuse it only to retry that intent. */
export function newIdempotencyKey(): string {
  return crypto.randomUUID();
}

// ---- Responses --------------------------------------------------------------------------------

function parseRetryAfter(res: Response): number | undefined {
  const raw = res.headers.get('Retry-After');
  if (raw === null || !/^\d{1,9}$/.test(raw.trim())) return undefined;
  return Number(raw.trim());
}

function isProblem(v: unknown): v is Problem {
  if (typeof v !== 'object' || v === null) return false;
  const p = v as Record<string, unknown>;
  return (
    typeof p.type === 'string' && typeof p.title === 'string' && typeof p.status === 'number' && typeof p.code === 'string'
  );
}

async function readProblem(res: Response): Promise<Problem | undefined> {
  const ct = (res.headers.get('Content-Type') ?? '').toLowerCase();
  const isJson = ct.startsWith('application/problem+json') || ct.startsWith('application/json');
  if (!isJson) return undefined;
  try {
    const body: unknown = JSON.parse(await res.text());
    return isProblem(body) ? body : undefined;
  } catch {
    return undefined;
  }
}

/** The result of a successful call. */
export type CallResult<Op extends OperationId> =
  | { notModified: false; data: OperationResponse<Op>; etag?: string; requestId?: string; replayed: boolean }
  | { notModified: true; data?: undefined; etag?: string; requestId?: string; replayed: false };

export interface CallOptions<Op extends OperationId> {
  path?: OperationPathParams<Op>;
  query?: OperationQuery<Op>;
  body?: OperationBody<Op>;
  /** The ETag the user reviewed. Required by approve, optional on reject. */
  ifMatch?: string;
  /** An ETag the client holds. A match answers 304 and the result has notModified: true. */
  ifNoneMatch?: string;
  /** Required by every state-changing operation. One key per confirmed intent. */
  idempotencyKey?: string;
  signal?: AbortSignal;
  /** Use this token instead of the stored one (sign-in check). A 401 then does not sign the user out. */
  token?: string;
}

/** Call one /v1 operation from the generated table. Never retries. */
export async function call<Op extends OperationId>(opId: Op, opts: CallOptions<Op> = {}): Promise<CallResult<Op>> {
  const remaining = cooldownRemainingMs();
  if (remaining > 0) {
    const seconds = Math.ceil(remaining / 1000);
    const limited = cooldownStatus === 429;
    throw new ApiError({
      status: cooldownStatus,
      code: limited ? 'rate_limited' : 'unavailable',
      message: limited ? userMessage(429, 'rate_limited', seconds) : userMessage(503, 'unavailable', seconds),
      retryAfterSeconds: seconds,
    });
  }

  const spec = (operations as Record<string, unknown>)[opId] as OpSpec | undefined;
  // Only operations of the generated table, and only under /v1, can be called.
  if (!spec || !spec.path.startsWith('/v1/')) throw invalid('Unknown operation.');
  const explicitToken = opts.token !== undefined;
  const token = explicitToken ? (opts.token ?? null) : getToken();

  const url =
    buildPath(spec, opts.path as Record<string, string> | undefined) +
    buildQuery(spec, opts.query as Record<string, unknown> | undefined);
  assertNoCredentialsInUrl(url, token);

  const headers: Record<string, string> = { Accept: 'application/json, application/problem+json' };
  if (token) headers['Authorization'] = `Bearer ${token}`;

  if (spec.idempotencyKey !== 'none') {
    if (opts.idempotencyKey === undefined) {
      if (spec.idempotencyKey === 'required') throw invalid('An Idempotency-Key is required for this operation.');
    } else {
      if (!IDEMPOTENCY_KEY.test(opts.idempotencyKey)) throw invalid('The Idempotency-Key is malformed.');
      headers['Idempotency-Key'] = opts.idempotencyKey;
    }
  } else if (opts.idempotencyKey !== undefined) {
    throw invalid('This operation does not take an Idempotency-Key.');
  }

  if (spec.ifMatch === 'none') {
    if (opts.ifMatch !== undefined) throw invalid('This operation does not take If-Match.');
  } else if (opts.ifMatch === undefined || opts.ifMatch === '') {
    // Mirrors the gateway's 428 so that nothing is sent without the reviewed ETag.
    if (spec.ifMatch === 'required') throw invalid('Review the action again before deciding it.', 'precondition_required');
  } else {
    headers['If-Match'] = opts.ifMatch;
  }

  if (opts.ifNoneMatch !== undefined) {
    if (!spec.ifNoneMatch) throw invalid('This operation does not take If-None-Match.');
    headers['If-None-Match'] = opts.ifNoneMatch;
  }

  let body: string | undefined;
  if (opts.body !== undefined) {
    if (!spec.hasBody) throw invalid('This operation has no request body.');
    headers['Content-Type'] = 'application/json';
    body = JSON.stringify(opts.body);
  }

  let res: Response;
  try {
    res = await fetch(url, {
      method: spec.method,
      headers,
      body,
      credentials: 'omit',
      cache: 'no-store',
      redirect: 'error',
      referrerPolicy: 'no-referrer',
      signal: opts.signal,
    });
  } catch (err) {
    if (opts.signal?.aborted) throw err;
    throw new ApiError({ status: 0, code: 'network_error', message: 'Cannot reach the gateway.' });
  }

  const requestId = res.headers.get('X-Request-Id') ?? undefined;
  const etag = res.headers.get('ETag') ?? undefined;

  if (res.status === 304 && spec.notModified) {
    return { notModified: true, etag: etag ?? opts.ifNoneMatch, requestId, replayed: false };
  }

  if (res.ok) {
    let data: unknown;
    try {
      data = JSON.parse(await res.text());
    } catch {
      data = undefined;
    }
    if (typeof data !== 'object' || data === null) {
      throw new ApiError({
        status: res.status,
        code: 'unexpected_response',
        message: 'The gateway sent an unexpected response.',
        requestId,
      });
    }
    return {
      notModified: false,
      data: data as OperationResponse<Op>,
      etag,
      requestId,
      replayed: res.headers.get('Idempotent-Replayed') === 'true',
    };
  }

  const problem = await readProblem(res);
  const retryAfterSeconds = parseRetryAfter(res);
  const code = problem?.code ?? 'unexpected_response';

  if (res.status === 429) startCooldown(429, retryAfterSeconds ?? DEFAULT_429_S);
  else if (res.status === 503) startCooldown(503, retryAfterSeconds ?? DEFAULT_503_S);
  if (res.status === 401 && !explicitToken) clearToken();

  throw new ApiError({
    status: res.status,
    code,
    message: userMessage(res.status, code, retryAfterSeconds, problem),
    problem,
    requestId,
    retryAfterSeconds,
  });
}

// ---- Pagination -------------------------------------------------------------------------------

export type PagedOp = 'listIncidents' | 'listActions' | 'listAuditEntries';
export type PageItem<Op extends PagedOp> = OperationResponse<Op>['items'][number];
export type PageQuery<Op extends PagedOp> = Omit<OperationQuery<Op>, 'cursor'>;

export interface Page<T> {
  items: T[];
  /** Opaque. Pass it back unmodified. Undefined on the last page. */
  nextCursor?: string;
}

/** One page of a collection. The cursor is passed back unmodified. */
export async function listPage<Op extends PagedOp>(
  opId: Op,
  query: PageQuery<Op>,
  cursor?: string,
  signal?: AbortSignal,
): Promise<Page<PageItem<Op>>> {
  const q = (cursor === undefined ? { ...query } : { ...query, cursor }) as OperationQuery<Op>;
  const res = await call(opId, { query: q, signal });
  if (res.notModified) throw new ApiError({ status: 304, code: 'unexpected_response', message: 'The gateway sent an unexpected response.' });
  const page = res.data as { items: PageItem<Op>[]; next_cursor?: string };
  if (!Array.isArray(page.items)) {
    throw new ApiError({ status: 200, code: 'unexpected_response', message: 'The gateway sent an unexpected response.', requestId: res.requestId });
  }
  return { items: page.items, nextCursor: page.next_cursor || undefined };
}

export interface Collected<T> {
  items: T[];
  /** Set when more pages exist (the bound was reached or a page failed). */
  nextCursor?: string;
  /** Set when a page failed. The items fetched before it are kept. */
  error?: ApiError;
}

/** Follow next_cursor for at most maxPages pages (default 5). Stops at the first error. */
export async function collectPages<Op extends PagedOp>(
  opId: Op,
  query: PageQuery<Op>,
  opts: { maxPages?: number; signal?: AbortSignal } = {},
): Promise<Collected<PageItem<Op>>> {
  const maxPages = Math.max(1, opts.maxPages ?? 5);
  const items: PageItem<Op>[] = [];
  let cursor: string | undefined;
  for (let i = 0; i < maxPages; i++) {
    let page: Page<PageItem<Op>>;
    try {
      page = await listPage(opId, query, cursor, opts.signal);
    } catch (err) {
      if (err instanceof ApiError) return { items, nextCursor: cursor, error: err };
      throw err;
    }
    items.push(...page.items);
    // A cursor that repeats would loop forever.
    if (!page.nextCursor || page.nextCursor === cursor) return { items };
    cursor = page.nextCursor;
  }
  return { items, nextCursor: cursor };
}

// ---- Helpers used by components ---------------------------------------------------------------

export async function listModuleHealth(signal?: AbortSignal): Promise<OperationResponse<'listModuleHealth'>['items']> {
  const res = await call('listModuleHealth', { signal });
  return res.notModified ? [] : res.data.items;
}

export function listActions(query: PageQuery<'listActions'> = {}, cursor?: string, signal?: AbortSignal) {
  return listPage('listActions', query, cursor, signal);
}

export function listIncidents(query: PageQuery<'listIncidents'> = {}, cursor?: string, signal?: AbortSignal) {
  return listPage('listIncidents', query, cursor, signal);
}

export function listAuditEntries(query: PageQuery<'listAuditEntries'> = {}, cursor?: string, signal?: AbortSignal) {
  return listPage('listAuditEntries', query, cursor, signal);
}

export function getOllinAI(signal?: AbortSignal) {
  return call('getOllinAI', { signal }).then((r) => (r.notModified ? undefined : r.data));
}

/**
 * The explanation of an action with its ETag. The ETag is what approve needs. With ifNoneMatch, a
 * resource that did not change answers { notModified: true }.
 */
export function getActionExplanation(actionId: string, ifNoneMatch?: string, signal?: AbortSignal) {
  return call('getActionExplanation', { path: { action_id: actionId }, ifNoneMatch, signal });
}

interface DecisionOptions {
  reason?: string;
  signal?: AbortSignal;
}

/** Approve an action. etag is the ETag of the explanation the user reviewed; the call is refused without it. */
export function approveAction(actionId: string, etag: string, idempotencyKey: string, opts: DecisionOptions = {}) {
  return call('approveAction', {
    path: { action_id: actionId },
    ifMatch: etag,
    idempotencyKey,
    body: opts.reason ? { reason: opts.reason } : undefined,
    signal: opts.signal,
  });
}

/** Reject an action. etag is optional: without it the gateway still refuses to overwrite a decided action. */
export function rejectAction(actionId: string, etag: string | undefined, idempotencyKey: string, opts: DecisionOptions = {}) {
  return call('rejectAction', {
    path: { action_id: actionId },
    ifMatch: etag,
    idempotencyKey,
    body: opts.reason ? { reason: opts.reason } : undefined,
    signal: opts.signal,
  });
}

export function pauseModule(moduleId: string, idempotencyKey: string, opts: DecisionOptions = {}) {
  return call('pauseModule', {
    path: { module_id: moduleId },
    idempotencyKey,
    body: opts.reason ? { reason: opts.reason } : undefined,
    signal: opts.signal,
  });
}

export function resumeModule(moduleId: string, idempotencyKey: string, opts: DecisionOptions = {}) {
  return call('resumeModule', {
    path: { module_id: moduleId },
    idempotencyKey,
    body: opts.reason ? { reason: opts.reason } : undefined,
    signal: opts.signal,
  });
}

/**
 * Check a token against the gateway without storing it. Resolves true when it is accepted.
 *
 * It calls GET /v1/modules/health (scope health:read, the same scope as GET /v1/info). /v1/info answers
 * 503 not_ready in a gateway built without SetInfoProvider, which would make sign-in fail for a valid
 * token. /v1/modules/health is always served and is the first call the dashboard makes anyway.
 */
export async function verifyToken(token: string): Promise<boolean> {
  try {
    await call('listModuleHealth', { token });
    return true;
  } catch (err) {
    if (err instanceof ApiError && (err.status === 401 || err.status === 403)) return false;
    throw err;
  }
}
