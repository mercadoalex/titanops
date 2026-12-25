import { useCallback, useEffect, useState } from 'react';
import { getActionExplanation } from '../api/client';
import type { ActionExplanation } from '../api/generated/titanops-v1';
import { OverrideControls } from './OverrideControls';

interface ExplainViewProps {
  actionId: string | null;
  onClose: () => void;
}

export function ExplainView({ actionId, onClose }: ExplainViewProps) {
  const [detail, setDetail] = useState<ActionExplanation | null>(null);
  const [etag, setEtag] = useState<string | undefined>(undefined);
  const [error, setError] = useState<string | null>(null);
  const [loading, setLoading] = useState(false);
  // Bumped by onDecided to load the explanation again (and its new ETag).
  const [reloads, setReloads] = useState(0);
  const reload = useCallback(() => setReloads((n) => n + 1), []);

  useEffect(() => {
    setDetail(null);
    setEtag(undefined);
  }, [actionId]);

  useEffect(() => {
    if (!actionId) return;

    let active = true;
    const controller = new AbortController();
    setLoading(true);

    getActionExplanation(actionId, undefined, controller.signal)
      .then((res) => {
        if (active && !res.notModified) {
          setDetail(res.data);
          setEtag(res.etag);
          setError(null);
        }
      })
      .catch((err) => {
        if (!active) return;
        // The ETag on screen is no longer known to be current, so approve and reject must not use it.
        setEtag(undefined);
        setError(err instanceof Error ? err.message : 'Failed to fetch explanation');
      })
      .finally(() => {
        if (active) setLoading(false);
      });

    return () => {
      active = false;
      controller.abort();
    };
  }, [actionId, reloads]);

  if (!actionId) return null;

  return (
    <aside className="explain-view" aria-labelledby="explain-heading" role="complementary">
      <header className="explain-header">
        <h3 id="explain-heading">Action Explanation</h3>
        <button type="button" onClick={onClose} aria-label="Close explanation">
          ✕
        </button>
      </header>

      {loading && <p>Loading...</p>}
      {error && (
        <p role="alert" className="error-message">
          {error}
        </p>
      )}

      {detail && (
        <div className="explain-content">
          <dl>
            <dt>Module</dt>
            <dd>{detail.module}</dd>
            <dt>Confidence</dt>
            <dd>{detail.confidence}%</dd>
            <dt>Outcome</dt>
            <dd>{detail.outcome}</dd>
            <dt>Timestamp</dt>
            <dd>
              <time dateTime={detail.timestamp}>
                {new Date(detail.timestamp).toLocaleString()}
              </time>
            </dd>
          </dl>

          <h4>Reasoning Chain</h4>
          <dl className="reasoning-chain">
            <dt>Observation</dt>
            <dd>{detail.reasoning.observation}</dd>
            <dt>Analysis</dt>
            <dd>{detail.reasoning.analysis}</dd>
            <dt>Action</dt>
            <dd>{detail.reasoning.action}</dd>
          </dl>

          {detail.reasoning.alternatives && detail.reasoning.alternatives.length > 0 && (
            <>
              <h4>Alternatives Considered</h4>
              <ul>
                {detail.reasoning.alternatives.map((alt, i) => (
                  <li key={i}>{alt}</li>
                ))}
              </ul>
            </>
          )}

          <OverrideControls
            key={actionId}
            actionId={detail.action_id}
            moduleId={detail.module}
            outcome={detail.outcome}
            etag={etag}
            onDecided={reload}
            disabled={loading}
          />
        </div>
      )}
    </aside>
  );
}
