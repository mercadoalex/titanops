import { useState } from 'react';
import { setToken } from '../api/auth';
import { verifyToken } from '../api/client';

/** Asks for a gateway access token and stores it for this browser tab only. */
export function SignIn() {
  const [value, setValue] = useState('');
  const [error, setError] = useState<string | null>(null);
  const [checking, setChecking] = useState(false);

  async function handleSubmit(e: React.FormEvent) {
    e.preventDefault();
    const token = value.trim();
    if (!token) return;
    setChecking(true);
    setError(null);
    try {
      if (await verifyToken(token)) {
        setToken(token);
      } else {
        setError('That token was not accepted.');
      }
    } catch {
      setError('Could not reach the gateway. Check that it is running and try again.');
    } finally {
      setChecking(false);
      setValue('');
    }
  }

  return (
    <main className="signin">
      <form onSubmit={handleSubmit} aria-labelledby="signin-title">
        <h1 id="signin-title">TitanOps</h1>
        <p>Enter your access token to continue. Ask the platform administrator if you do not have one.</p>
        {error && (
          <p role="alert" className="error-message">
            {error}
          </p>
        )}
        <label htmlFor="token">Access token</label>
        <input
          id="token"
          type="password"
          autoComplete="off"
          spellCheck={false}
          value={value}
          onChange={(e) => setValue(e.target.value)}
          disabled={checking}
        />
        <button type="submit" disabled={checking || value.trim() === ''}>
          {checking ? 'Checking…' : 'Sign in'}
        </button>
      </form>
    </main>
  );
}
