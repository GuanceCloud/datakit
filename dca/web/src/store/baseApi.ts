import { QueryReturnValue } from '@reduxjs/toolkit/query';
import {
  BaseQueryFn,
  createApi,
  FetchArgs,
  fetchBaseQuery,
  FetchBaseQueryError,
  FetchBaseQueryMeta,
} from '@reduxjs/toolkit/query/react';
import { alertError } from 'src/helper/helper';
import { ResonseError } from './type';
import { notifySessionExpired } from 'src/api/session';

import i18n from '../i18n';

const baseQuery = fetchBaseQuery({
  baseUrl: '',
});

// Polling endpoints can fail together during a DCA restart. Show one useful
// connection notice for the burst, while preserving every rejected request.
let nextConnectionNotice = 0

function isResponseError(value: unknown): value is ResonseError {
  return !!value && typeof value === "object" && "errorCode" in value
}

function isFetchAbortError(error: FetchBaseQueryError): boolean {
  return "status" in error
    && error.status === "FETCH_ERROR"
    && "error" in error
    && typeof error.error === "string"
    && error.error.includes("AbortError")
}

export function getMsg(err: ResonseError, params?: Record<string, string>): string {
  if (!err) {
    return i18n.t("api.unknown_error")
  }

  let msg = i18n.t("api." + err.errorCode, params)
  if (err.message) {
    msg += ": " + formatErrorMessage(err.message)
  }

  return msg
}

function formatErrorMessage(message: unknown): string {
  if (typeof message === "string") {
    return message
  }

  if (message instanceof Error) {
    return message.message
  }

  if (typeof message === "object") {
    try {
      return JSON.stringify(message)
    } catch {
      return String(message)
    }
  }

  return String(message)
}

const fetchWithIntercept: BaseQueryFn<
  string | FetchArgs,
  unknown,
  FetchBaseQueryError
> = async (args, api, extraOptions) => {
  const result: QueryReturnValue<
    any,
    FetchBaseQueryError,
    FetchBaseQueryMeta
  > = await baseQuery(args, api, extraOptions);

  const { data, error } = result;
  const responseError = isResponseError(data) ? data : error && 'data' in error && isResponseError(error.data) ? error.data : undefined
  if (notifySessionExpired(responseError, error && typeof error.status === 'number' ? error.status : undefined)) {
    return { error: { status: 401, data: responseError } }
  }
  if (error) {
    if (isFetchAbortError(error)) {
      return Promise.reject(error);
    }

    const errorData = "data" in error ? error.data : undefined

    if (isResponseError(errorData)) {
      alertError(getMsg(errorData))
    } else {
      const connection = error.status === 'FETCH_ERROR' || error.status === 'TIMEOUT_ERROR'
        || (typeof error.status === 'number' && [502, 503, 504].includes(error.status))
      const message = error.status === 'TIMEOUT_ERROR' ? 'api.network.error.timeout'
        : connection ? 'api.connection.unavailable'
        : error.status === 'PARSING_ERROR' ? 'api.response.invalid' : 'api.server.unavailable'
      if (!connection || Date.now() >= nextConnectionNotice) {
        alertError(i18n.t(message))
        if (connection) nextConnectionNotice = Date.now() + 30000
      }
    }

    return Promise.reject(errorData || error);
  }

  if (!data) {
    alertError(i18n.t('api.response.empty'))
    return Promise.reject(new Error("empty response data"));
  }

  if (typeof data !== 'object' || typeof data.code !== 'number') {
    alertError(i18n.t('api.response.invalid'))
    return Promise.reject(new Error('invalid response data'))
  }

  if (data?.code !== 200) {
    alertError(getMsg(data))
    return Promise.reject(data?.message)
  }

  return result

};

export { fetchWithIntercept };

export const baseApi = createApi({
  baseQuery: fetchWithIntercept,
  reducerPath: 'baseApi',
  keepUnusedDataFor: 60, //cache time seconds 
  tagTypes: ['Datakit', 'Pipeline', 'Config', 'Workspace', 'CurrentWorkspace'],
  refetchOnMountOrArgChange: 30,
  endpoints: () => ({}),
});
