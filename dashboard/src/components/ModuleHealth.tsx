import { useEffect, useState } from 'react';
import { listModuleHealth } from '../api/client';
import type { ModuleHealth as ModuleHealthType } from '../api/generated/titanops-v1';

// The v1 state is an open enum: an unknown state renders as its raw text.
const STATE_LABELS: Record<string, string> = {
  healthy: 'Healthy',
  degraded: 'Degraded',
  unhealthy: 'Unhealthy',
};

function stateClass(state: string): string {
  switch (state) {
    case 'healthy':
      return 'status-operational';
    case 'degraded':
      return 'status-degraded';
    case 'unhealthy':
      return 'status-unavailable';
    default:
      return '';
  }
}

export function ModuleHealth() {
  const [modules, setModules] = useState<ModuleHealthType[]>([]);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    let active = true;
    const controller = new AbortController();

    async function poll() {
      try {
        const data = await listModuleHealth(controller.signal);
        if (active) {
          setModules(data);
          setError(null);
        }
      } catch (err) {
        if (active) setError(err instanceof Error ? err.message : 'Failed to fetch health');
      }
    }

    poll();
    const interval = setInterval(poll, 5000); // refresh every 5s
    return () => {
      active = false;
      controller.abort();
      clearInterval(interval);
    };
  }, []);

  return (
    <section aria-labelledby="module-health-heading">
      <h2 id="module-health-heading">Module Health</h2>
      {error && (
        <p role="alert" className="error-message">
          {error}
        </p>
      )}
      <ul className="module-health-list" role="list">
        {modules.map((m) => (
          <li key={m.module} className={`module-health-item ${stateClass(m.state)}`}>
            <span
              className="status-indicator"
              aria-label={`${m.module} status: ${STATE_LABELS[m.state] ?? m.state}`}
            />
            <span className="module-name">{m.module}</span>
            <span className="module-status">{STATE_LABELS[m.state] ?? m.state}</span>
            <time className="module-since" dateTime={m.last_check}>
              checked {new Date(m.last_check).toLocaleString()}
            </time>
          </li>
        ))}
      </ul>
    </section>
  );
}
