import type { PersistedState } from 'redux-persist';

// In-flight requests cannot resume across a page reload. Also discard API cache
// persisted by older builds, while retaining the user's workspace and history.
export function migrateSessionState(state: PersistedState, cacheKey: string): Promise<PersistedState> {
  if (!state) return Promise.resolve(state);
  const restored = { ...state };
  delete (restored as Record<string, unknown>)[cacheKey];
  // AIX lists now live only in the mounted page, not in persisted Redux state.
  delete (restored as Record<string, unknown>).datakitaix;
  return Promise.resolve(restored);
}
