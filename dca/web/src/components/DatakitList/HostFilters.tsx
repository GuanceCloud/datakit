import { useEffect, useRef, useState } from 'react'
import { Button, Checkbox, Collapse, Empty, Input, Modal, Popover, Spin, Tag, Tooltip } from 'antd'
import { FilterOutlined, PlusOutlined, PushpinFilled, PushpinOutlined, SearchOutlined, SettingOutlined } from '@ant-design/icons'
import { useTranslation } from 'react-i18next'
import { AgentType, useLazyGetHostFacetsQuery } from 'src/store/datakitApi'
import { IDatakit } from 'src/store/type'
import './HostExplorer.scss'

export type HostCondition = { field: string, operator: string, value: string[] }
export const serializeConditions = (items: HostCondition[], relation = 'and') => items.length ? JSON.stringify({ relation, items }) : ''
export const fieldLabel = (field: string, t: (key: string) => string) => field.startsWith('tag:') ? field.slice(4) : t('host_explorer.fields.' + field)
export const parseHost = (host: IDatakit): IDatakit => {
  try { return { ...host, global_host_tags: JSON.parse(host.global_host_tags_string || '{}') || {} } }
  catch { return { ...host, global_host_tags: {} } }
}

export function FacetValues({ field, search, conditions, relation = 'and', onChange, revision = 0, workspaceUUID, agentType = "datakit" }: {
  field: string, search: string, conditions: HostCondition[], relation?: string, revision?: number, workspaceUUID?: string, agentType?: AgentType, onChange: (field: string, values: string[]) => void
}) {
  const { t } = useTranslation()
  const [query, setQuery] = useState('')
  const [options, setOptions] = useState<{value: string, count: number}[]>([])
  const [more, setMore] = useState(false)
  const [error, setError] = useState(false)
  const [inventoryUnknown, setInventoryUnknown] = useState(0)
  const retryTimer = useRef<ReturnType<typeof setTimeout>>()
  const retries = useRef(0)
  const [loading, setLoading] = useState(true)
  const [request, { isFetching }] = useLazyGetHostFacetsQuery()
  const pending = useRef<ReturnType<typeof request>>()
  const generation = useRef(0)
  const scope = JSON.stringify([agentType, workspaceUUID, field, search, query])
  const previousScope = useRef(scope)
  const selected = conditions.find(item => item.field === field && item.operator === 'in')?.value || []
  // The backend excludes this field when computing its candidate values too.
  const filter = serializeConditions(conditions.filter(item => item.field !== field), relation)
  const load = async (offset: number, currentGeneration = generation.current, targetCount = options.length) => {
    pending.current?.abort()
    setLoading(true)
    try {
      const items: {value: string, count: number}[] = []
      let hasMore = false
      let inventoryUnknownValue = 0
      // Refresh every loaded page so selecting a value does not collapse a long list.
      do {
        const result = request({ field, search, filter, q: query, offset: offset + items.length, workspaceUUID, ...(agentType === "datakitaix" ? { agentType } : {}) })
        pending.current = result
        const response = await result.unwrap()
        if (generation.current !== currentGeneration) return
        if (!response.success) { setError(true); return }
        items.push(...response.content.items)
        hasMore = response.content.hasMore
        inventoryUnknownValue = response.content.inventory_unknown_count || 0
        if (!response.content.items.length) break
      } while (!offset && hasMore && items.length < targetCount)
      setError(false)
      setOptions(prev => {
        const incoming = new Map(items.map(item => [item.value, item]))
        const retained = offset ? prev : prev.filter(item => incoming.has(item.value)).map(item => incoming.get(item.value)!)
        const known = new Set(retained.map(item => item.value))
        return [...retained, ...items.filter(item => !known.has(item.value))]
      })
      setMore(hasMore)
      const unknown = field === 'collectors' ? inventoryUnknownValue : 0
      setInventoryUnknown(unknown)
      clearTimeout(retryTimer.current)
      if (unknown > 0 && retries.current++ < 10) retryTimer.current = setTimeout(() => load(0, currentGeneration, items.length), 3000)
    } catch { if (generation.current === currentGeneration) setError(true) }
    finally { if (generation.current === currentGeneration) setLoading(false) }
  }
  useEffect(() => {
    const invalidate = () => { generation.current++ }
    const current = ++generation.current
    const targetCount = previousScope.current === scope ? options.length : 0
    if (previousScope.current !== scope) {
      previousScope.current = scope
      setOptions([]); setMore(false)
    }
    setLoading(true); setError(false); retries.current = 0; clearTimeout(retryTimer.current)
    const timer = setTimeout(() => load(0, current, targetCount), 250)
    return () => { clearTimeout(timer); clearTimeout(retryTimer.current); invalidate(); pending.current?.abort() }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [field, search, filter, query, revision, workspaceUUID, agentType])
  return <div className="facet-values">
    <Input size="small" allowClear prefix={<SearchOutlined />} aria-label={t('host_explorer.search_values')} placeholder={t('host_explorer.search_values')} value={query} onChange={e => setQuery(e.target.value)} />
    <div className="facet-options">
      {options.map(option => <div className="facet-value" key={option.value}>
        <Checkbox aria-label={t('host_explorer.toggle_value', { value: option.value || t('host_explorer.empty_value') })} checked={selected.includes(option.value)} onChange={e => onChange(field, e.target.checked ? [...selected, option.value] : selected.filter(v => v !== option.value))} />
        <button type="button" className="facet-value-label" title={t('host_explorer.select_only', { value: option.value || t('host_explorer.empty_value') })} onClick={() => onChange(field, [option.value])}>{option.value || t('host_explorer.empty_value')}</button>
        <span className="facet-count">{option.count}</span>
      </div>)}
      {loading && <div className="facet-loading"><Spin size="small" /></div>}
      {error && <Button type="link" size="small" onClick={() => load(0)}>{t('host_explorer.retry_values')}</Button>}
      {!loading && !error && !inventoryUnknown && options.length === 0 && <div className="facet-empty host-muted">{t('no_data')}</div>}
      {inventoryUnknown > 0 && <div className="host-muted" role="status">{t('host_explorer.inventory_pending', { count: inventoryUnknown })}<Button type="link" size="small" onClick={() => { retries.current = 0; load(0) }}>{t('refresh')}</Button></div>}
      {more && <Button type="link" size="small" disabled={loading} loading={isFetching} onClick={() => load(options.length)}>{t('host_explorer.load_more')}</Button>}
    </div>
  </div>
}

const defaultFields = ['collectors', 'status', 'version', 'tag:env', 'tag:project', 'tag:region', 'tag:team']

export function HostFilters({ search, conditions, relation = 'and', onChange, storageKey, revision = 0, workspaceUUID, agentType = "datakit" }: {
  search: string, conditions: HostCondition[], relation?: string, onChange: (field: string, values: string[]) => void, storageKey: string, revision?: number, workspaceUUID?: string, agentType?: AgentType
}) {
  const { t } = useTranslation()
  const defaults = agentType === 'datakitaix' ? defaultFields.filter(field => field !== 'collectors') : defaultFields
  const [keyword, setKeyword] = useState('')
  const [manage, setManage] = useState(false)
  const [pinned, setPinned] = useState<string[]>(defaults)
  const [draft, setDraft] = useState<string[]>([])
  const [fields, setFields] = useState<string[]>([])
  const [more, setMore] = useState(false)
  const [error, setError] = useState(false)
  const [request, { isFetching }] = useLazyGetHostFacetsQuery()
  const requestGeneration = useRef(0)
  useEffect(() => {
    try { const saved = JSON.parse(localStorage.getItem(storageKey) || 'null'); setPinned(Array.isArray(saved) && saved.every(v => typeof v === 'string') ? saved : defaults) }
    catch { setPinned(defaults) }
    // The parent remounts the filters when the agent type changes.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [storageKey])
  useEffect(() => {
    const invalidate = () => { requestGeneration.current++ }
    const generation = ++requestGeneration.current
    let pending: ReturnType<typeof request> | undefined
    setFields([]); setMore(false)
    const timer = setTimeout(() => {
      pending = request({ q: keyword, workspaceUUID, ...(agentType === "datakitaix" ? { agentType } : {}) })
      pending.unwrap().then(response => {
        if (generation !== requestGeneration.current) return
        if (response.success) { setFields(response.content.items.map(item => item.value).filter(field => agentType !== 'datakitaix' || field !== 'collectors')); setMore(response.content.hasMore); setError(false) }
        else setError(true)
      }).catch(() => { if (generation === requestGeneration.current) setError(true) })
    }, 250)
    return () => { clearTimeout(timer); invalidate(); pending?.abort() }
  }, [keyword, request, storageKey, revision, workspaceUUID, agentType])
  const loadMore = async () => {
    const generation = requestGeneration.current
    try {
      const response = await request({ q: keyword, offset: fields.length, workspaceUUID, ...(agentType === "datakitaix" ? { agentType } : {}) }).unwrap()
      if (generation !== requestGeneration.current) return
      if (!response.success) { setError(true); return }
      setFields(prev => Array.from(new Set([...prev, ...response.content.items.map(item => item.value).filter(field => agentType !== 'datakitaix' || field !== 'collectors')])))
      setMore(response.content.hasMore)
    } catch { setError(true) }
  }
  const matchesField = (field: string) => [field, fieldLabel(field, t)].some(value => value.toLowerCase().includes(keyword.toLowerCase()))
  const matchingBuiltins = ['collectors', 'status', 'version', 'os', 'host_name', 'run_in_container'].filter(field => agentType !== 'datakitaix' || field !== 'collectors').filter(matchesField)
  const matchingDefaults = defaults.filter(matchesField)
  const visibleFields = keyword ? Array.from(new Set([...matchingBuiltins, ...matchingDefaults, ...pinned.filter(matchesField), ...fields])) : Array.from(new Set([...pinned, ...conditions.map(item => item.field)]))
  return <aside className="host-facets" aria-label={t('host_explorer.quick_filters')}>
    <div className="facet-heading"><strong>{t('host_explorer.quick_filters')}</strong><Tooltip title={t('host_explorer.manage_fields')}><Button type="text" size="small" aria-label={t('host_explorer.manage_fields')} icon={<SettingOutlined />} onClick={() => { setDraft(pinned); setManage(true); setKeyword('') }} /></Tooltip></div>
    <Input allowClear prefix={<SearchOutlined />} placeholder={t('host_explorer.search_fields')} value={keyword} onChange={e => setKeyword(e.target.value)} />
    <Collapse ghost items={visibleFields.map(field => ({
      key: field, label: <span title={field}>{fieldLabel(field, t)}</span>,
      extra: conditions.some(item => item.field === field) ? <FilterOutlined /> : undefined,
      children: <FacetValues agentType={agentType} workspaceUUID={workspaceUUID} revision={revision} field={field} search={search} conditions={conditions} relation={relation} onChange={onChange} />
    }))} />
    {keyword && more && <Button type="link" onClick={loadMore} loading={isFetching}>{t('host_explorer.load_more')}</Button>}
    {error && <div role="alert">{t('host_explorer.retry_values')}</div>}
    <Button type="link" onClick={() => { setDraft(pinned); setManage(true); setKeyword('') }}>{t('host_explorer.all_fields')}</Button>
    <Modal title={t('host_explorer.manage_fields')} open={manage} onCancel={() => { setManage(false); setKeyword('') }} onOk={() => {
      setPinned(draft); try { localStorage.setItem(storageKey, JSON.stringify(draft)) } catch { /* Display preferences may be unavailable in private browsing. */ }
      setManage(false); setKeyword('')
    }}>
      <p className="host-muted">{t('host_explorer.pin_description')}</p>
      <Input allowClear prefix={<SearchOutlined />} placeholder={t('host_explorer.search_fields')} value={keyword} onChange={e => setKeyword(e.target.value)} />
      <div className="field-manager">
        {Array.from(new Set([...matchingBuiltins, ...matchingDefaults, ...draft.filter(matchesField), ...fields])).map(field => <div key={field}>
          <span title={field}>{fieldLabel(field, t)}</span>
          <Button type="text" aria-label={t(draft.includes(field) ? 'host_explorer.unpin' : 'host_explorer.pin', { field: fieldLabel(field, t) })} icon={draft.includes(field) ? <PushpinFilled /> : <PushpinOutlined />} onClick={() => setDraft(prev => prev.includes(field) ? prev.filter(f => f !== field) : [...prev, field])} />
        </div>)}
        {more && <Button type="link" onClick={loadMore} loading={isFetching}>{t('host_explorer.load_more')}</Button>}
      </div>
    </Modal>
  </aside>
}

export function HostTags({ host, onFilter }: { host: IDatakit, onFilter: (field: string, values: string[]) => void }) {
  const { t } = useTranslation()
  const [query, setQuery] = useState('')
  const entries = Object.entries(host.global_host_tags || {}).sort(([a], [b]) => {
    const rank = (key: string) => key === 'env' ? 0 : key === 'project' ? 1 : 2
    return rank(a) - rank(b) || a.localeCompare(b)
  })
  return <div className="host-tag-summary">
    {entries.slice(0, 2).map(([key, value]) => <Tooltip key={key} title={key + ': ' + value}><Tag onClick={() => onFilter('tag:' + key, [value])}>{key}:{value || t('host_explorer.empty_value')}</Tag></Tooltip>)}
    {entries.length > 2 && <Popover trigger="click" placement="bottomRight" title={host.host_name + ' · ' + t('host_explorer.tag_count', { count: entries.length })} content={<div className="host-tags-popover">
      <Input allowClear prefix={<SearchOutlined />} placeholder={t('host_explorer.search_tags')} value={query} onChange={e => setQuery(e.target.value)} />
      <div className="host-tag-details">{entries.filter(([key, value]) => (key + ' ' + value).toLowerCase().includes(query.toLowerCase())).map(([key, value]) => <div key={key}>
        <span title={key}>{key}</span><span title={value}>{value || t('host_explorer.empty_value')}</span>
        <Button size="small" type="text" icon={<PlusOutlined />} aria-label={t('host_explorer.add_tag_filter', { key, value })} onClick={() => onFilter('tag:' + key, [value])} />
      </div>)}</div>
    </div>}><Button size="small">+{entries.length - 2}</Button></Popover>}
    {entries.length === 0 && <span className="host-muted">—</span>}
  </div>
}

export function HostCollectors({ host, onFilter }: { host: IDatakit, onFilter: (field: string, values: string[]) => void }) {
  const { t } = useTranslation()
  const [query, setQuery] = useState('')
  const [open, setOpen] = useState(false)
  if (!host.collectors) return <Tooltip title={t('host_explorer.inventory_unknown')}><span className="host-muted">{t('host_explorer.unknown')}</span></Tooltip>
  const collectors = Array.from(new Set(host.collectors)).sort()
  if (!collectors.length) return <span className="host-muted">—</span>
  const matches = collectors.filter(name => name.toLowerCase().includes(query.toLowerCase()))
  return <Popover open={open} onOpenChange={setOpen} trigger="click" placement="bottomLeft"
    title={host.host_name + ' · ' + t('host_explorer.collector_count', { count: collectors.length })}
    content={<div className="host-collectors-popover">
      <Input allowClear prefix={<SearchOutlined />} placeholder={t('host_explorer.search_collectors')} value={query} onChange={event => setQuery(event.target.value)} />
      <div className="collector-popover-list">{matches.map(name => <div key={name}>
        <span title={name}>{name}</span>
        <Button type="link" size="small" icon={<PlusOutlined />} aria-label={t('host_explorer.filter_collector', { name })} onClick={() => { onFilter('collectors', [name]); setOpen(false) }}>{t('filter')}</Button>
      </div>)}
      {!matches.length && <Empty image={Empty.PRESENTED_IMAGE_SIMPLE} description={t('host_explorer.no_results')} />}</div>
      <div className="host-muted">{t('host_explorer.inventory_time', { time: new Date(host.inventory_updated_at || host.updated_at).toLocaleString(), interpolation: { escapeValue: false } })}</div>
    </div>}>
    <button type="button" className="collector-summary-button" aria-label={t('host_explorer.show_collectors', { host: host.host_name, count: collectors.length })}>
      <span>{collectors[0]}</span>{collectors.length > 1 && <small>+{collectors.length - 1}</small>}
    </button>
  </Popover>
}
