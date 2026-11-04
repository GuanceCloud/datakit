import { migrateSessionState } from './sessionPersistence';

it('drops saved pending requests and permissions while retaining session data', async () => {
  const state = {
    _persist: { version: -1, rehydrated: true },
    baseApi: { queries: { hosts: { status: 'pending' }, permissions: { status: 'fulfilled' } } },
    datakitaix: { value: [{ id: 'old-aix-host' }] },
    workspace: { uuid: 'workspace-1' },
    user: { name: 'manager' },
    history: { hosts: ['host-1'] },
  };
  const restored = await migrateSessionState(state, 'baseApi');
  expect(restored).toEqual({
    _persist: state._persist, workspace: state.workspace, user: state.user, history: state.history,
  });
  expect(state.baseApi.queries.hosts.status).toBe('pending');
});

it('accepts a new session without persisted state', async () => {
  await expect(migrateSessionState(undefined, 'baseApi')).resolves.toBeUndefined();
});
