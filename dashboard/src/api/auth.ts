// Bearer token handling for the gateway.
//
// The token lives in sessionStorage: it is cleared when the tab closes and is not shared
// across tabs. It is never put in a URL or in the build. Anything that can run script in
// this page can read it, so keep third-party scripts out of the dashboard.

const KEY = 'titanops_token';
const listeners = new Set<() => void>();

export function getToken(): string | null {
  try {
    return sessionStorage.getItem(KEY);
  } catch {
    return null;
  }
}

export function setToken(token: string): void {
  sessionStorage.setItem(KEY, token);
  listeners.forEach((l) => l());
}

export function clearToken(): void {
  try {
    sessionStorage.removeItem(KEY);
  } catch {
    // Storage unavailable: nothing to clear.
  }
  listeners.forEach((l) => l());
}

/** Subscribe to sign-in and sign-out. Returns an unsubscribe function. */
export function onAuthChange(listener: () => void): () => void {
  listeners.add(listener);
  return () => {
    listeners.delete(listener);
  };
}
