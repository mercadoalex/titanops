import type {
  ModuleHealth,
  AutonomousAction,
  AuditEntry,
  AuditFilter,
  CorrelatedIncident,
  OverrideRequest,
  ExplainDetail,
  OllinAIResponse,
} from '../types';

import { clearToken, getToken } from './auth';

const BASE = '/api';

/** An error response from the gateway. */
export class ApiError extends Error {
  constructor(public readonly status: number, message: string) {
    super(message);
    this.name = 'ApiError';
  }
}

function describe(status: number, statusText: string): string {
  if (status === 401) return 'Your session is not valid. Sign in again.';
  if (status === 403) return 'Your role does not allow this action.';
  return `API error ${status}: ${statusText}`;
}

/** Perform a request with the stored token. A 401 signs the user out. */
export async function requestWithToken<T>(path: string, token: string | null, init?: RequestInit): Promise<T> {
  const headers: Record<string, string> = { 'Content-Type': 'application/json' };
  if (token) headers['Authorization'] = `Bearer ${token}`;
  const res = await fetch(`${BASE}${path}`, { ...init, headers: { ...headers, ...(init?.headers as Record<string, string>) } });
  if (!res.ok) {
    throw new ApiError(res.status, describe(res.status, res.statusText));
  }
  return res.json() as Promise<T>;
}

async function request<T>(path: string, init?: RequestInit): Promise<T> {
  try {
    return await requestWithToken<T>(path, getToken(), init);
  } catch (err) {
    if (err instanceof ApiError && err.status === 401) clearToken();
    throw err;
  }
}

/** Check a token against the gateway without storing it. Resolves true when it is accepted. */
export async function verifyToken(token: string): Promise<boolean> {
  try {
    await requestWithToken<unknown>('/health', token);
    return true;
  } catch (err) {
    if (err instanceof ApiError && (err.status === 401 || err.status === 403)) return false;
    throw err;
  }
}

/** Fetch health status of all modules. */
export function fetchHealth(): Promise<ModuleHealth[]> {
  return request<ModuleHealth[]>('/health');
}

/** Fetch recent autonomous actions. */
export function fetchActions(limit = 50): Promise<AutonomousAction[]> {
  return request<AutonomousAction[]>(`/actions?limit=${limit}`);
}

/** Fetch explainability detail for a specific action. */
export function fetchExplain(actionID: string): Promise<ExplainDetail> {
  return request<ExplainDetail>(`/explain/${encodeURIComponent(actionID)}`);
}

/** Fetch correlated incidents within a time window (minutes). */
export function fetchCorrelations(windowMinutes = 60): Promise<CorrelatedIncident[]> {
  return request<CorrelatedIncident[]>(`/correlations?window=${windowMinutes}m`);
}

/** Submit an operator override (approve, reject, pause, resume). */
export function postOverride(override: OverrideRequest): Promise<void> {
  return request<void>('/overrides', {
    method: 'POST',
    body: JSON.stringify(override),
  });
}

/** Fetch audit trail entries with optional filters. */
export function fetchAudit(filter: AuditFilter = {}): Promise<AuditEntry[]> {
  const params = new URLSearchParams();
  if (filter.since) params.set('since', filter.since);
  if (filter.module) params.set('module', filter.module);
  if (filter.action_type) params.set('action_type', filter.action_type);
  if (filter.page !== undefined) params.set('page', String(filter.page));
  if (filter.page_size !== undefined) params.set('page_size', String(filter.page_size));
  const qs = params.toString();
  return request<AuditEntry[]>(`/audit${qs ? `?${qs}` : ''}`);
}

/** Fetch OllinAI deployment risk and DORA metrics. */
export function fetchOllinAI(): Promise<OllinAIResponse> {
  return request<OllinAIResponse>('/ollinai');
}
