import { useRef, useState } from 'react';
import {
  ApiError,
  approveAction,
  newIdempotencyKey,
  pauseModule,
  rejectAction,
  resumeModule,
} from '../api/client';

interface OverrideControlsProps {
  actionId: string;
  moduleId: string;
  /** Outcome of the action as last loaded. Only `pending` can be approved or rejected. */
  outcome: string;
  /** ETag of the explanation the operator is looking at. Approve is refused without it. */
  etag?: string;
  /** Called after a decision, and after a refusal that means the action changed, so the caller reloads it. */
  onDecided?: () => void;
  /** True while the explanation is being reloaded: the ETag is stale, so nothing can be confirmed. */
  disabled?: boolean;
}

type Operation = 'approve' | 'reject' | 'pause' | 'resume';

const DONE: Record<Operation, string> = {
  approve: 'Action approved successfully',
  reject: 'Action rejected successfully',
  pause: 'Module paused successfully',
  resume: 'Module resumed successfully',
};

export function OverrideControls({ actionId, moduleId, outcome, etag, onDecided, disabled = false }: OverrideControlsProps) {
  const [pending, setPending] = useState<Operation | null>(null);
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [success, setSuccess] = useState<string | null>(null);
  // Set synchronously so that a second click in the same tick cannot send a second request.
  const inFlight = useRef(false);

  const decidable = !disabled && outcome === 'pending';
  const canApprove = decidable && etag !== undefined && etag !== '';

  async function handleConfirm() {
    if (!pending || disabled || inFlight.current) return;
    inFlight.current = true;
    const operation = pending;
    // One key per confirmation. There is no automatic retry, so it is never reused.
    const key = newIdempotencyKey();
    setSubmitting(true);
    setError(null);
    setSuccess(null);

    try {
      switch (operation) {
        case 'approve':
          await approveAction(actionId, etag ?? '', key);
          break;
        case 'reject':
          await rejectAction(actionId, etag, key);
          break;
        case 'pause':
          await pauseModule(moduleId, key);
          break;
        case 'resume':
          await resumeModule(moduleId, key);
          break;
      }
      setSuccess(DONE[operation]);
      setPending(null);
      onDecided?.();
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Override failed');
      setPending(null);
      // The action changed (412, 428) or was already decided (409): show the current state. The operator
      // must confirm again; nothing is re-sent here.
      if (err instanceof ApiError && (err.status === 412 || err.status === 428 || err.status === 409)) {
        onDecided?.();
      }
    } finally {
      inFlight.current = false;
      setSubmitting(false);
    }
  }

  function handleCancel() {
    setPending(null);
    setError(null);
  }

  return (
    <div className="override-controls" role="group" aria-label="Override controls">
      {error && (
        <p role="alert" className="error-message">
          {error}
        </p>
      )}
      {success && (
        <p role="status" className="success-message">
          {success}
        </p>
      )}

      {!pending && (
        <>
          {!decidable && !disabled && <p className="override-note">Only pending actions can be approved or rejected.</p>}
          <div className="override-buttons">
            <button
              type="button"
              onClick={() => setPending('approve')}
              disabled={!canApprove}
              className="btn-approve"
            >
              Approve
            </button>
            <button
              type="button"
              onClick={() => setPending('reject')}
              disabled={!decidable}
              className="btn-reject"
            >
              Reject
            </button>
            <button type="button" onClick={() => setPending('pause')} disabled={disabled} className="btn-pause">
              Pause
            </button>
            <button type="button" onClick={() => setPending('resume')} disabled={disabled} className="btn-resume">
              Resume
            </button>
          </div>
        </>
      )}

      {pending && (
        <div className="override-confirm" role="alertdialog" aria-describedby="confirm-message">
          <p id="confirm-message">
            Confirm <strong>{pending}</strong>{' '}
            {pending === 'pause' || pending === 'resume'
              ? `for module ${moduleId}?`
              : `for action ${actionId.slice(0, 8)}?`}
          </p>
          <button
            type="button"
            onClick={handleConfirm}
            disabled={submitting || disabled}
            className="btn-confirm"
          >
            {submitting ? 'Submitting...' : 'Confirm'}
          </button>
          <button
            type="button"
            onClick={handleCancel}
            disabled={submitting}
            className="btn-cancel"
          >
            Cancel
          </button>
        </div>
      )}
    </div>
  );
}
