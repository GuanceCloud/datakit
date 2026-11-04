import { notifySessionExpired } from './session'

export type ConfigOperation = 'create' | 'update' | 'delete'
export type ConfigApply = 'save' | 'reload' | 'restart'
export type ConfigResource = 'collector_config' | 'snmp_profile'
export type ConfigFile = { content?: string, revision: string }
export type CollectorChoice = { name: string, files: string[], sample_config: string }
export type CollectorCatalog = { host_id: string, host_name: string, collectors: CollectorChoice[], profile_templates?: string[] }

export function readCollectorCatalog(host: string, signal?: AbortSignal) {
  return configRequest<CollectorCatalog>(`/hosts/${encodeURIComponent(host)}/collector-catalog`, { signal })
}
export type ConfigTask = { id: string, state: string, created_at: number }
export type ConfigTaskInfo = { task: ConfigTask, resource?: ConfigResource, operation: string, input: string, file_name: string, apply: ConfigApply, counts?: { state: string, count: number }[] }
export type ConfigTargetResult = { host_id: string, host_name?: string, state: string, config_status: string, apply_status: string, error_code: string }
export type ConfigTaskRequest = { resource?: ConfigResource, operation: ConfigOperation, input: string, file_name: string, content?: string, apply: ConfigApply, targets: { host_id: string, revision?: string }[] }

export const snmpProfileTemplate = 'extends: [generic-router.yaml]\nsysobjectid: "1.3.6.1.4.1.12345.*"\ndevice:\n  vendor: custom\n'

export async function readSNMPProfileCatalog(host: string, signal?: AbortSignal): Promise<CollectorCatalog> {
  const value = await configRequest<{host_id: string, host_name: string, files: string[], templates?: string[]}>(`/hosts/${encodeURIComponent(host)}/snmp-profiles`, { signal })
  return { host_id: value.host_id, host_name: value.host_name, collectors: [{ name: 'snmp', files: value.files, sample_config: snmpProfileTemplate }], profile_templates: value.templates || [] }
}

export function readSNMPProfileTemplate(host: string, file: string, signal?: AbortSignal) {
  return configRequest<ConfigFile>(`/hosts/${encodeURIComponent(host)}/snmp-profile?` + new URLSearchParams({ file_name: file, category: 'builtin' }), { signal })
}

export function readSNMPProfile(host: string, file: string, signal?: AbortSignal) {
  return configRequest<ConfigFile>(`/hosts/${encodeURIComponent(host)}/snmp-profile?` + new URLSearchParams({ file_name: file }), { signal })
}

export function validateSNMPProfile(host: string, operation: ConfigOperation, file: string, content: string, signal?: AbortSignal) {
  return configRequest(`/hosts/${encodeURIComponent(host)}/snmp-profile/validate`, { method: 'POST', signal, body: { operation, file_name: file, ...(operation === 'delete' ? {} : { content }) } })
}

export class BulkConfigError extends Error {
  constructor(public code: string, message: string) { super(message) }
}

// Bound retained precheck bodies; identical files across hosts share one copy.
export class ReviewContentCache {
  private bodies = new Map<string, string>()
  private bytes = 0
  constructor(private limit = 16 * 1024 * 1024) {}

  retain(content: string): string {
    const existing = this.bodies.get(content)
    if (existing !== undefined) return existing
    const bytes = new TextEncoder().encode(content).length
    if (this.bytes + bytes > this.limit) throw new BulkConfigError('review.capacity', 'Precheck content limit reached. Select fewer hosts.')
    this.bodies.set(content, content)
    this.bytes += bytes
    return content
  }
}

export async function configRequest<T>(path: string, options: { method?: string, body?: unknown, key?: string, signal?: AbortSignal } = {}): Promise<T> {
  const controller = new AbortController()
  const cancel = () => controller.abort()
  if (options.signal?.aborted) controller.abort()
  options.signal?.addEventListener('abort', cancel, { once: true })
  const timer = setTimeout(cancel, 30000)
  try {
    const response = await fetch('/api/bulk-config' + path, {
      method: options.method || 'GET', credentials: 'same-origin', signal: controller.signal,
      headers: { 'Content-Type': 'application/json', ...(options.key ? { 'Idempotency-Key': options.key } : {}) },
      body: options.body === undefined ? undefined : JSON.stringify(options.body),
    })
    const result = await response.json()
    notifySessionExpired(result, response.status)
    if (!response.ok || !result.success) throw new BulkConfigError(result.errorCode || 'request.failed', result.message || 'Request failed')
    return result.content as T
  } finally {
    clearTimeout(timer)
    options.signal?.removeEventListener('abort', cancel)
  }
}

export function readCollectorConfig(host: string, input: string, file: string, signal?: AbortSignal) {
  return configRequest<ConfigFile>(`/hosts/${encodeURIComponent(host)}/collector-config?` + new URLSearchParams({ input, file_name: file }), { signal })
}

// Highlight the changed block without rendering thousands of individual nodes.
export function configDiff(before: string, after: string) {
  const left = before.match(/[^\n]*\n|[^\n]+$/g) || [], right = after.match(/[^\n]*\n|[^\n]+$/g) || []
  let start = 0, end = 0
  while (start < Math.min(left.length, right.length) && left[start] === right[start]) start++
  while (end < Math.min(left.length, right.length) - start && left[left.length - end - 1] === right[right.length - end - 1]) end++
  const segment = (lines: string[], from: number, to: number) => lines.slice(from, to).join('')
  return { prefix: segment(left, 0, start), before: segment(left, start, left.length - end), after: segment(right, start, right.length - end), suffix: end ? left.slice(left.length - end).join('') : '' }
}
