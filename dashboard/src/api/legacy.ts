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

// Temporary: the old /api client. Components still import these functions (re-exported by client.ts)
// until FEAT-003 moves them to the /v1 wrapper and deletes this file and src/types/index.ts.


const BASE = '/api';

/** An error response from the gateway. */
class LegacyApiError extends Error {
  constructor(public readonly status: number, message: string) {
    super(message);
    this.name = 'LegacyApiError';
  }
}

function describe(status: number, statusText: string): string {
  if (status === 401) return 'Your session is not valid. Sign in again.';
  if (status === 403) return 'Your role does not allow this action.';
  return `API error ${status}: ${statusText}`;
}

/** Perform a request with the stored token. A 401 signs the user out. */
async function requestWithToken<T>(path: string, token: string | null, init?: RequestInit): Promise<T> {
  const headers: Record<string, string> = { 'Content-Type': 'application/json' };
  if (token) headers['Authorization'] = `Bearer ${token}`;
  const res = await fetch(`${BASE}${path}`, { ...init, headers: { ...headers, ...(init?.headers as Record<string, string>) } });
  if (!res.ok) {
    throw new LegacyApiError(res.status, describe(res.status, res.statusText));
  }
  return res.json() as Promise<T>;
}

async function request<T>(path: string, init?: RequestInit): Promise<T> {
  try {
    return await requestWithToken<T>(path, getToken(), init);
  } catch (err) {
    if (err instanceof LegacyApiError && err.status === 401) clearToken();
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
