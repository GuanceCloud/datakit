import { configureStore } from '@reduxjs/toolkit'
import { waitFor } from '@testing-library/react'

const mockTransport = jest.fn()
jest.mock('@standard-schema/utils', () => ({ SchemaError: class SchemaError extends Error {} }))
jest.mock('src/store/baseApi', () => ({
  baseApi: require('@reduxjs/toolkit/query/react').createApi({
    reducerPath: 'releaseApi',
    baseQuery: (args: unknown) => mockTransport(args),
    endpoints: () => ({}),
  }),
}))

import api from './datakitApi'

it('isolates in-flight host requests when the workspace changes', async () => {
  let complete: any
  mockTransport.mockImplementationOnce(() => new Promise(resolve => { complete = resolve }))
  mockTransport.mockResolvedValue({ data: { success: true, code: 200, content: { data: [{ id: 'host-B', workspace_uuid: 'workspace-B' }] } } })
  const store = configureStore({ reducer: { [api.reducerPath]: api.reducer }, middleware: getDefault => getDefault().concat(api.middleware) })
  const args = { pageIndex: 1, pageSize: 20, search: '', filter: '', sortBy: 'id' as const, sortOrder: 'asc' as const }
  const oldRequest = store.dispatch(api.endpoints.getDatakitList.initiate({ ...args, workspaceUUID: 'workspace-A' }))
  await waitFor(() => expect(mockTransport).toHaveBeenCalledTimes(1))
  // Match a lazy trigger after the workspace session cookie has changed.
  // The pending old response must neither fulfill nor overwrite the new query.
  oldRequest.unsubscribe()
  const newRequest = store.dispatch(api.endpoints.getDatakitList.initiate({ ...args, workspaceUUID: 'workspace-B' }, { forceRefetch: true }))
  complete({ data: { success: true, code: 200, content: { data: [{ id: 'host-A', workspace_uuid: 'workspace-A' }] } } })
  const result = await newRequest.unwrap()
  expect(mockTransport).toHaveBeenCalledTimes(2)
  expect(api.endpoints.getDatakitList.select({ ...args, workspaceUUID: 'workspace-B' })(store.getState()).data).toEqual(result)
  newRequest.unsubscribe()
  store.dispatch(api.util.resetApiState())
  expect(result.content.data[0].workspace_uuid).toBe('workspace-B')
})
