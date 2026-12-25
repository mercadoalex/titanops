import { useEffect, useState } from 'react';
import { listAuditEntries } from '../api/client';
import type { AuditEntry } from '../api/generated/titanops-v1';

const PAGE_SIZE = 20;

interface Filter {
  module?: string;
  action_type?: string;
}

export function AuditTrail() {
  const [entries, setEntries] = useState<AuditEntry[]>([]);
  const [filter, setFilter] = useState<Filter>({});
  // Cursors of the pages after the first. The last one is the current page; empty means the first page.
  const [trail, setTrail] = useState<string[]>([]);
  const [nextCursor, setNextCursor] = useState<string | undefined>(undefined);
  const [error, setError] = useState<string | null>(null);
  const [loading, setLoading] = useState(false);

  useEffect(() => {
    let active = true;
    const controller = new AbortController();
    setLoading(true);

    listAuditEntries(
      { page_size: PAGE_SIZE, module: filter.module, action_type: filter.action_type },
      trail[trail.length - 1],
      controller.signal,
    )
      .then((page) => {
        if (active) {
          setEntries(page.items);
          setNextCursor(page.nextCursor);
          setError(null);
        }
      })
      .catch((err) => {
        if (active) setError(err instanceof Error ? err.message : 'Failed to fetch audit trail');
      })
      .finally(() => {
        if (active) setLoading(false);
      });

    return () => {
      active = false;
      controller.abort();
    };
  }, [filter, trail]);

  function handleModuleFilter(module: string) {
    setFilter((prev) => ({ ...prev, module: module || undefined }));
    setTrail([]);
  }

  function handleActionTypeFilter(actionType: string) {
    setFilter((prev) => ({ ...prev, action_type: actionType || undefined }));
    setTrail([]);
  }

  function handleNextPage() {
    if (nextCursor) setTrail((prev) => [...prev, nextCursor]);
  }

  function handlePrevPage() {
    setTrail((prev) => prev.slice(0, -1));
  }

  return (
    <section aria-labelledby="audit-heading">
      <h2 id="audit-heading">Audit Trail</h2>

      <div className="audit-filters" role="group" aria-label="Audit trail filters">
        <label htmlFor="audit-module-filter">
          Module:{' '}
          <select
            id="audit-module-filter"
            value={filter.module ?? ''}
            onChange={(e) => handleModuleFilter(e.target.value)}
          >
            <option value="">All</option>
            <option value="earthworm">Earthworm</option>
            <option value="tlapix">Tlapix</option>
            <option value="ebeecontrol">eBeeControl</option>
            <option value="quack">Quack</option>
            <option value="ollinai">OllinAI</option>
          </select>
        </label>

        <label htmlFor="audit-action-filter">
          Action Type:{' '}
          <select
            id="audit-action-filter"
            value={filter.action_type ?? ''}
            onChange={(e) => handleActionTypeFilter(e.target.value)}
          >
            <option value="">All</option>
            <option value="pod_restart">Pod Restart</option>
            <option value="node_cordon">Node Cordon</option>
            <option value="workload_reschedule">Workload Reschedule</option>
            <option value="isolate_pod">Isolate Pod</option>
            <option value="alert_operator">Alert Operator</option>
            <option value="forensic_report">Forensic Report</option>
          </select>
        </label>
      </div>

      {error && (
        <p role="alert" className="error-message">
          {error}
        </p>
      )}
      {loading && <p>Loading...</p>}

      <div className="audit-table-container" role="region" aria-label="Audit trail entries" tabIndex={0}>
        <table className="audit-table">
          <thead>
            <tr>
              <th scope="col">Timestamp</th>
              <th scope="col">Module</th>
              <th scope="col">Action</th>
              <th scope="col">Trigger</th>
              <th scope="col">Confidence</th>
              <th scope="col">Reasoning</th>
              <th scope="col">Outcome</th>
              <th scope="col">Identity</th>
            </tr>
          </thead>
          <tbody>
            {entries.map((entry, i) => (
              <tr key={`${entry.time}-${i}`}>
                <td>
                  <time dateTime={entry.time}>
                    {new Date(entry.time).toLocaleString()}
                  </time>
                </td>
                <td>{entry.module}</td>
                <td>{entry.action_type}</td>
                <td className="audit-trigger">{entry.trigger_event ?? 'n/a'}</td>
                <td>{entry.confidence === undefined ? 'n/a' : `${entry.confidence}%`}</td>
                <td className="audit-reasoning">{entry.reasoning ?? 'n/a'}</td>
                <td>{entry.outcome}</td>
                <td>{entry.identity || 'n/a'}</td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>

      <nav className="audit-pagination" aria-label="Audit trail pagination">
        <button type="button" onClick={handlePrevPage} disabled={trail.length === 0 || loading}>
          ← Previous
        </button>
        <span>Page {trail.length + 1}</span>
        <button
          type="button"
          onClick={handleNextPage}
          disabled={!nextCursor || loading}
        >
          Next →
        </button>
      </nav>
    </section>
  );
}
