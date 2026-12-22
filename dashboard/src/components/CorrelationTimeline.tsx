import { useEffect, useState } from 'react';
import { listIncidents } from '../api/client';
import type { Incident } from '../api/generated/titanops-v1';

export function CorrelationTimeline() {
  const [incidents, setIncidents] = useState<Incident[]>([]);
  const [windowMinutes, setWindowMinutes] = useState(60);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    let active = true;
    const controller = new AbortController();

    async function load() {
      try {
        const page = await listIncidents(
          {
            page_size: 50,
            detected_after: new Date(Date.now() - windowMinutes * 60000).toISOString(),
          },
          undefined,
          controller.signal,
        );
        if (active) {
          setIncidents(page.items);
          setError(null);
        }
      } catch (err) {
        if (active)
          setError(err instanceof Error ? err.message : 'Failed to fetch correlations');
      }
    }

    load();
    const interval = setInterval(load, 15000);
    return () => {
      active = false;
      controller.abort();
      clearInterval(interval);
    };
  }, [windowMinutes]);

  return (
    <section aria-labelledby="correlation-heading">
      <h2 id="correlation-heading">Correlation Timeline</h2>

      <label htmlFor="time-window-select">
        Time Window:{' '}
        <select
          id="time-window-select"
          value={windowMinutes}
          onChange={(e) => setWindowMinutes(Number(e.target.value))}
        >
          <option value={15}>15 min</option>
          <option value={30}>30 min</option>
          <option value={60}>60 min</option>
          <option value={120}>2 hours</option>
          <option value={360}>6 hours</option>
        </select>
      </label>

      {error && (
        <p role="alert" className="error-message">
          {error}
        </p>
      )}

      <ol className="correlation-list" role="list">
        {incidents.map((incident) => (
          <li key={incident.id} className="correlation-item">
            <header className="correlation-header">
              <span className="correlation-id">{incident.id.slice(0, 8)}</span>
              <span className="correlation-confidence">
                Confidence: {incident.confidence}%
              </span>
              <time dateTime={incident.detected_at}>
                {new Date(incident.detected_at).toLocaleString()}
              </time>
            </header>
            <p className="correlation-narrative">{incident.narrative}</p>
            <ul className="correlation-modules" aria-label="Contributing modules">
              {incident.modules.map((mod) => (
                <li key={mod} className="module-tag">
                  {mod}
                </li>
              ))}
            </ul>
            <p className="matched-attrs">
              Matched: {incident.matched_attributes.join(', ')}
            </p>
            <p className="correlation-action">
              {incident.action_taken
                ? `Action taken - outcome: ${incident.action_outcome ?? 'unknown'}`
                : 'No action taken'}
            </p>
          </li>
        ))}
      </ol>
    </section>
  );
}
