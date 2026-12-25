import { useEffect, useState } from 'react';
import { listActions } from '../api/client';
import type { Action } from '../api/generated/titanops-v1';

interface ActionsFeedProps {
  onSelectAction?: (actionId: string) => void;
}

export function ActionsFeed({ onSelectAction }: ActionsFeedProps) {
  const [actions, setActions] = useState<Action[]>([]);
  const [moduleFilter, setModuleFilter] = useState<string>('');
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    let active = true;
    const controller = new AbortController();

    async function load() {
      try {
        // Newest first (the v1 default). The module filter is applied by the server.
        const page = await listActions(
          { page_size: 50, module: moduleFilter ? [moduleFilter] : undefined },
          undefined,
          controller.signal,
        );
        if (active) {
          setActions(page.items);
          setError(null);
        }
      } catch (err) {
        if (active) setError(err instanceof Error ? err.message : 'Failed to fetch actions');
      }
    }

    load();
    const interval = setInterval(load, 10000);
    return () => {
      active = false;
      controller.abort();
      clearInterval(interval);
    };
  }, [moduleFilter]);

  return (
    <section aria-labelledby="actions-feed-heading">
      <h2 id="actions-feed-heading">Recent Actions</h2>

      <div className="actions-filters" role="group" aria-label="Actions feed filters">
        <label htmlFor="actions-module-filter">
          Module:{' '}
          <select
            id="actions-module-filter"
            value={moduleFilter}
            onChange={(e) => setModuleFilter(e.target.value)}
          >
            <option value="">All</option>
            <option value="earthworm">Earthworm</option>
            <option value="tlapix">Tlapix</option>
            <option value="ebeecontrol">eBeeControl</option>
            <option value="quack">Quack</option>
            <option value="ollinai">OllinAI</option>
          </select>
        </label>
      </div>

      {error && (
        <p role="alert" className="error-message">
          {error}
        </p>
      )}
      <ol className="actions-feed-list" role="list">
        {actions.map((action) => (
          <li key={action.id} className="action-item">
            <header className="action-header">
              <strong>{action.module}</strong>
              <span className="action-type">{action.action_type}</span>
              <span className={`action-outcome outcome-${action.outcome}`}>
                {action.outcome}
              </span>
              <time dateTime={action.time}>
                {new Date(action.time).toLocaleString()}
              </time>
            </header>
            <dl className="reasoning-chain">
              <dt>Observation</dt>
              <dd>{action.reasoning.observation}</dd>
              <dt>Analysis</dt>
              <dd>{action.reasoning.analysis}</dd>
              <dt>Action</dt>
              <dd>{action.reasoning.action}</dd>
            </dl>
            <p className="action-confidence">
              Confidence: {action.confidence}%
            </p>
            {onSelectAction && (
              <button
                type="button"
                className="explain-button"
                onClick={() => onSelectAction(action.id)}
                aria-label={`Explain action ${action.id}`}
              >
                Explain
              </button>
            )}
          </li>
        ))}
      </ol>
    </section>
  );
}
