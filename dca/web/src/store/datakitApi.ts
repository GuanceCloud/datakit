import { baseApi } from "./baseApi"
import { IDatakitResponse, IDatakit, IDatakitStat, IFilter, PageQuery, PageInfo, ISearchValue } from "./type"

export const buildDatakitURL = (path: string, params?: Record<string, unknown>) => {
  if (!params) {
    return path
  }

  const query = Object.entries(params)
    .filter(([, value]) => value !== undefined && value !== null && value !== "")
    .map(([key, value]) => `${encodeURIComponent(key)}=${encodeURIComponent(String(value))}`)

  if (query.length === 0) {
    return path
  }

  return `${path}?${query.join("&")}`
}

export type AgentType = "datakit" | "datakitaix"
const agentAPIPath = (agentType: AgentType = "datakit") => `/api/${agentType}`

const getURL = (datakit: IDatakit, url: string) => {
  return buildDatakitURL(`${agentAPIPath(datakit.os === "aix" ? "datakitaix" : "datakit")}/${url}`, {
    datakit_id: datakit.id,
  })
}

type DatakitPageResponse<T> = IDatakitResponse<
  {
    data: T
    pageInfo?: PageInfo
    hasAIX?: boolean
  }
>
export interface DatakitListParams extends PageQuery {
  agentType?: AgentType
  // Used in RTK Query's cache key; authorization still comes from the session.
  workspaceUUID?: string
  search?: string
  version?: string
  isOnline?: string
  minLastUpdateTime?: number
  filter?: string
  sortBy?: 'id' | 'host_name' | 'updated_at'
  sortOrder?: 'asc' | 'desc'
}

const datakitApi = baseApi.injectEndpoints({
  overrideExisting: false,
  endpoints(builder) {
    return {
      getDatakitStat: builder.query<IDatakitResponse<IDatakitStat>, IDatakit>({
        query: (datakit) => {
          return {
            url: getURL(datakit, "stats"),
          }
        }
      }),
      getDatakitList: builder.query<DatakitPageResponse<IDatakit[]>, DatakitListParams>({
        query: ({ pageIndex = 1, pageSize = 10, search = "", filter = "", minLastUpdateTime, sortBy, sortOrder, agentType }) => {
          const url = buildDatakitURL(`${agentAPIPath(agentType)}/list`, {
            pageIndex,
            pageSize,
            search,
            filter,
            minLastUpdateTime,
            sortBy,
            sortOrder,
          })
          return {
            url,
            method: "get",
          }
        },
        keepUnusedDataFor: 0,
      }),
      getDatakitListByID: builder.query<IDatakitResponse<IDatakit[]>, { ids?: string, conn_ids?: string, agentType?: AgentType, workspaceUUID?: string }>({
        query: ({ ids, conn_ids, agentType }) => {
          const url = buildDatakitURL(`${agentAPIPath(agentType)}/listByID`, {
            ids,
            conn_ids,
          })
          return {
            url,
            method: "get",
          }
        },
        keepUnusedDataFor: 0,
      }),
      getHostFacets: builder.query<IDatakitResponse<{ items: { value: string, count: number }[], hasMore: boolean, inventory_unknown_count?: number }>, { agentType?: AgentType, workspaceUUID?: string, field?: string, q?: string, search?: string, filter?: string, offset?: number }>({
        query: ({ workspaceUUID, agentType, ...params }) => ({ url: buildDatakitURL(`${agentAPIPath(agentType)}/facets`, params) }),
        keepUnusedDataFor: 0,
      }),
      getHostSelection: builder.query<IDatakitResponse<IDatakit[]>, { workspaceUUID?: string, search?: string, filter?: string }>({
        query: ({ workspaceUUID, ...params }) => ({ url: buildDatakitURL('/api/datakit/selection', params) }),
        keepUnusedDataFor: 0,
      }),
      getSearchValue: builder.query<IDatakitResponse<ISearchValue>, { agentType?: AgentType, workspaceUUID?: string } | void>({
        query: (scope) => {
          let url = `${agentAPIPath(scope?.agentType)}/searchValue`
          return {
            url,
            method: "get",
          }
        },
        keepUnusedDataFor: 0,
      }),
      getDatakitByID: builder.query<any, any>({
        query: (id) => {
          return {
            url: `datakits/${id}`,
          }
        }
      }),
      getFilter: builder.query<IDatakitResponse<IFilter>, IDatakit>({
        query: (datakit) => {
          return {
            url: getURL(datakit, "filter")
          }
        }
      }),
      reloadDatakit: builder.query<IDatakitResponse<any>, IDatakit>({
        query: (datakit) => {
          return {
            url: getURL(datakit, "restart"),
            method: "PUT"
          }
        },
      }),
      upgradeDatakit: builder.query<IDatakitResponse<any>, IDatakit & { targetVersion?: string }>({
        query: (datakit) => {
          if (datakit.os !== 'aix' && !datakit.targetVersion) throw new Error('DataKit upgrade target version is required')
          return {
            url: buildDatakitURL(`${agentAPIPath(datakit.os === 'aix' ? 'datakitaix' : 'datakit')}/upgrade`, { datakit_id: datakit.id, version: datakit.os === 'aix' ? undefined : datakit.targetVersion }),
            method: "POST"
          }
        },
      }),
      operateDatakit: builder.query<IDatakitResponse<any>, { ids: string, type: string, agentType?: AgentType }>({
        query: ({ ids, type, agentType }) => {
          return {
            url: buildDatakitURL(`${agentAPIPath(agentType)}/operation/${encodeURIComponent(type)}`, {
              ids,
            }),
            method: "POST"
          }
        },
      }),
      getDatakitAIXVersion: builder.query<IDatakitResponse<{ version: string }>, void>({
        query: () => ({ url: "/api/lastDatakitAIXVersion" }),
        keepUnusedDataFor: 0,
      }),
    }
  }
})

export const {
  useLazyGetDatakitAIXVersionQuery,
  useLazyGetHostFacetsQuery,
  useLazyGetHostSelectionQuery,
  useLazyGetDatakitStatQuery,
  useLazyGetFilterQuery,
  useLazyReloadDatakitQuery,
  useLazyUpgradeDatakitQuery,
  useLazyGetDatakitListQuery,
  useLazyGetDatakitListByIDQuery,
  useLazyOperateDatakitQuery,
  useLazyGetSearchValueQuery,
} = datakitApi

export default datakitApi
