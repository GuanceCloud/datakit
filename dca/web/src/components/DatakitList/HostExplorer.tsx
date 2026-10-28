import { useCallback, useContext, useEffect, useMemo, useRef, useState } from 'react'
import { useNavigate } from 'react-router-dom'
import { Avatar, Button, Dropdown, Input, Modal, Select, Space, Table, TableColumnsType, Tag } from 'antd'
import { DownOutlined, FilterOutlined, PlusOutlined, ReloadOutlined, SearchOutlined, SortAscendingOutlined } from '@ant-design/icons'
import { useDispatch } from 'react-redux'
import { useTranslation } from 'react-i18next'
import moment from 'moment'
import 'moment/locale/zh-cn'
import { useAppSelector } from 'src/hooks'
import { useCanManageDatakit } from 'src/hooks/useIsAdmin'
import { IDatakit } from 'src/store/type'
import { update } from 'src/store/datakit/datakit'
import { DatakitListParams, useLazyGetDatakitListQuery, useLazyGetHostSelectionQuery } from 'src/store/datakitApi'
import { alertError, isDatakitManagement } from 'src/helper/helper'
import { DashboardContext, getOSIcon } from 'src/pages/Dashboard/Dashboard'
import DatakitStatus from '../DatakitStatus/DatakitStatus'
import { AdditionColumnOptions } from './AdditionalColumnOptions/AdditionColumnOptions'
import { FacetValues, fieldLabel, HostCondition, HostCollectors, HostFilters, HostTags, parseHost, serializeConditions } from './HostFilters'
import { BulkHostOperation } from './BulkHostOperation'
import { DatakitVersion } from './DatakitVersion'
import './HostExplorer.scss'

export default function DatakitList() {
  const { t, i18n } = useTranslation()
  const timeLocale = (i18n?.resolvedLanguage || i18n?.language || 'en').toLowerCase().startsWith('zh') ? 'zh-cn' : 'en'
  const dispatch = useDispatch()
  const navigate = useNavigate()
  const isAdmin = useCanManageDatakit()
  const { currentWorkspace, latestDatakitVersions } = useContext(DashboardContext)
  const account = useAppSelector(state => state.user.value)
  const [search, setSearch] = useState('')
  const [debouncedSearch, setDebouncedSearch] = useState('')
  const [conditions, setConditions] = useState<HostCondition[]>([])
  const [relation, setRelation] = useState('and')
  const [page, setPage] = useState({ pageIndex: 1, pageSize: 20 })
  const [sort, setSort] = useState<Pick<DatakitListParams, 'sortBy' | 'sortOrder'>>({ sortBy: 'id', sortOrder: 'asc' })
  const [rows, setRows] = useState<IDatakit[]>([])
  const [revision, setRevision] = useState(0)
  const [total, setTotal] = useState(0)
  const [queryError, setQueryError] = useState('')
  const failed = !!queryError
  const [loadedQueryKey, setLoadedQueryKey] = useState('')
  const [collapsed, setCollapsed] = useState(false)
  const [selected, setSelected] = useState<IDatakit[]>([])
  const [allSelected, setAllSelected] = useState(false)
  const [resolving, setResolving] = useState(false)
  const [columnVisibility, setColumnVisibility] = useState<Record<string, boolean>>({})
  const [advanced, setAdvanced] = useState(false)
  const [draft, setDraft] = useState<HostCondition[]>([])
  const [draftRelation, setDraftRelation] = useState('and')
  const [operation, setOperation] = useState<{ type: 'restart' | 'upgrade', hosts: IDatakit[] }>()
  const [queryList, { isFetching }] = useLazyGetDatakitListQuery()
  const [resolveSelection] = useLazyGetHostSelectionQuery()
  const filter = serializeConditions(conditions, relation)
  const queryGeneration = useRef(0)
  const selectionGeneration = useRef(0)
  const params = useMemo(() => ({ ...page, ...sort, search: debouncedSearch, filter, workspaceUUID: currentWorkspace?.uuid }), [page, sort, debouncedSearch, filter, currentWorkspace?.uuid])
  const queryKey = JSON.stringify([currentWorkspace?.uuid, params])
  const pageReady = loadedQueryKey === queryKey
  const pageLoading = isFetching || (!pageReady && !failed)
  const resetSelection = useCallback(() => { selectionGeneration.current++; setSelected([]); setAllSelected(false); setResolving(false) }, [])
  const previousWorkspace = useRef(currentWorkspace?.uuid)
  useEffect(() => {
    if (previousWorkspace.current !== currentWorkspace?.uuid) {
      previousWorkspace.current = currentWorkspace?.uuid
      setOperation(undefined); setRows([]); setTotal(0); setSearch(''); setConditions([]); setRelation('and'); setPage(prev => ({ ...prev, pageIndex: 1 }))
      resetSelection()
    }
  }, [currentWorkspace?.uuid, resetSelection])
  useEffect(() => {
    if (search === debouncedSearch) return
    resetSelection()
    const timer = setTimeout(() => { setDebouncedSearch(search); setPage(prev => prev.pageIndex === 1 ? prev : { ...prev, pageIndex: 1 }) }, 300)
    return () => clearTimeout(timer)
  }, [search, debouncedSearch, resetSelection])
  useEffect(() => { resetSelection(); setPage(prev => prev.pageIndex === 1 ? prev : { ...prev, pageIndex: 1 }) }, [filter, resetSelection])
  const refresh = useCallback(async () => {
    const generation = ++queryGeneration.current
    try {
      const response = await queryList(params).unwrap()
      if (generation !== queryGeneration.current) return
      if (!response.success) throw new Error(response.message || t('network_error'))
      const info = response.content.pageInfo
      if ((info?.pageIndex !== undefined && info.pageIndex !== params.pageIndex) ||
          (info?.pageSize !== undefined && info.pageSize !== params.pageSize)) throw new Error(t('network_error'))
      const hosts = response.content.data.map(parseHost)
      setLoadedQueryKey(queryKey)
      setRows(hosts); dispatch(update(hosts)); setTotal(response.content.pageInfo?.totalCount || 0); setQueryError(''); setRevision(prev => prev + 1)
    } catch (error) {
      if (generation !== queryGeneration.current) return
      const invalidRegex = error === 'invalid regular expression'
        || (typeof error === 'object' && error !== null && (
          ('message' in error && error.message === 'invalid regular expression')
          || ('errorCode' in error && error.errorCode === 'params.filter.invalid_regex')))
      setQueryError(invalidRegex ? 'api.params.filter.invalid_regex' : 'network_error')
    }
  }, [queryList, params, queryKey, dispatch, t])
  useEffect(() => {
    const invalidate = () => { queryGeneration.current++ }
    refresh()
    const timer = setInterval(() => { if (document.visibilityState === 'visible') refresh() }, 30000)
    return () => { clearInterval(timer); invalidate() }
  }, [refresh, currentWorkspace?.uuid])
  useEffect(() => () => { selectionGeneration.current++ }, [])
  const changeFacet = useCallback((field: string, values: string[]) => {
    setConditions(prev => [...prev.filter(item => item.field !== field), ...(values.length ? [{ field, operator: 'in', value: values }] : [])])
  }, [])
  const changeSort = (value: typeof sort) => {
    resetSelection(); setSort(value); setPage(prev => prev.pageIndex === 1 ? prev : { ...prev, pageIndex: 1 })
  }
  const sortOptions: { key: string, sortBy: NonNullable<DatakitListParams['sortBy']>, sortOrder: NonNullable<DatakitListParams['sortOrder']>, label: string }[] = [
    { key: 'host_name:asc', sortBy: 'host_name', sortOrder: 'asc', label: t('host_explorer.sort_name_asc') },
    { key: 'host_name:desc', sortBy: 'host_name', sortOrder: 'desc', label: t('host_explorer.sort_name_desc') },
    { key: 'updated_at:desc', sortBy: 'updated_at', sortOrder: 'desc', label: t('host_explorer.sort_updated_desc') },
    { key: 'updated_at:asc', sortBy: 'updated_at', sortOrder: 'asc', label: t('host_explorer.sort_updated_asc') },
    { key: 'id:desc', sortBy: 'id', sortOrder: 'desc', label: t('host_explorer.sort_registered_desc') },
    { key: 'id:asc', sortBy: 'id', sortOrder: 'asc', label: t('host_explorer.sort_registered_asc') },
  ]
  const sortKey = `${sort.sortBy}:${sort.sortOrder}`
  const sortLabel = sortOptions.find(option => option.key === sortKey)?.label
  const selectAll = async () => {
    if (resolving || !total || pageLoading || search !== debouncedSearch || failed) return
    const generation = ++selectionGeneration.current
    setResolving(true)
    try {
      const response = await resolveSelection({ search: debouncedSearch, filter, workspaceUUID: currentWorkspace?.uuid }).unwrap()
      if (generation !== selectionGeneration.current) return
      if (!response.success) throw new Error(response.message)
      setSelected(response.content.map(parseHost)); setAllSelected(true)
    } catch (error) { if (generation === selectionGeneration.current) alertError(error) }
    finally { if (generation === selectionGeneration.current) setResolving(false) }
  }
  const startOperation = (type: 'restart' | 'upgrade', hosts: IDatakit[]) => {
    if (isAdmin && hosts.length && !pageLoading && search === debouncedSearch && !failed) setOperation({ type, hosts: [...hosts] })
  }
  const defaultColumns: TableColumnsType<IDatakit> = [
    { title: t('host_name'), key: 'host_name', fixed: 'left', width: 165, render: (_, host) => <Space><Avatar size={16} src={getOSIcon(host.os)} /><Button type="link" disabled={!isDatakitManagement(host)} onClick={() => navigate('/dashboard/runinfo', { state: { datakit: host } })}>{host.host_name}</Button></Space> },
    { title: 'IP', dataIndex: 'ip', key: 'ip', width: 112 },
    { title: t('host_explorer.fields.collectors'), key: 'collectors', width: 110, render: (_, host) => <HostCollectors host={host} onFilter={changeFacet} /> },
    { title: t('host_explorer.tags'), key: 'tags', width: 230, render: (_, host) => <HostTags host={host} onFilter={changeFacet} /> },
    { title: t('status_text'), key: 'status_text', width: 98, render: (_, host) => <DatakitStatus datakit={host} /> },
    { title: t('datakit_version'), dataIndex: 'version', key: 'datakit_version', width: 220,
      render: (_, host) => <DatakitVersion host={host} versions={latestDatakitVersions} canManage={isAdmin} onUpgrade={() => startOperation('upgrade', [host])} /> },
    { title: t('os_arch'), key: 'os_arch', width: 120, render: (_, host) => host.os + '/' + host.arch },
    { title: t('uptime'), key: 'uptime', hidden: true, width: 110, render: (_, host) => host.start_time ? moment.duration(Date.now() - host.start_time).locale(timeLocale).humanize() : '—' },
    { title: t('environment'), key: 'environment', hidden: true, render: (_, host) => host.global_host_tags.env || '—' },
    { title: t('last_update'), key: 'last_update', hidden: true, width: 175, render: (_, host) => moment(host.updated_at).format('YYYY-MM-DD HH:mm:ss') },
    { title: t('is_container_running'), key: 'is_container_running', hidden: true, width: 105, render: (_, host) => t(host.run_in_container ? 'yes' : 'no') },
    { title: t('operation'), key: 'operation', fixed: 'right', width: 100, render: (_, host) => <Space size={0}>
      <Button size="small" type="link" disabled={!isDatakitManagement(host)} onClick={() => navigate('/dashboard/runinfo', { state: { datakit: host } })}>{t('management')}</Button>
      <Dropdown trigger={['click']} menu={{ items: [{ key: 'restart', label: t('host_explorer.bulk_restart'), disabled: !isAdmin }, { key: 'upgrade', label: t('host_explorer.bulk_upgrade'), disabled: !isAdmin }], onClick: ({ key }) => startOperation(key as 'restart' | 'upgrade', [host]) }}><Button size="small" type="text" aria-label={t('host_explorer.more_actions')}>···</Button></Dropdown>
    </Space> }
  ]
  const columns = defaultColumns.map(column => ({ ...column, ellipsis: true, hidden: columnVisibility[String(column.key)] === undefined ? column.hidden : !columnVisibility[String(column.key)] }))
  const tableWidth = Math.max(1100, columns.filter(column => !column.hidden).reduce((width, column) => width + Number(column.width || 150), 48))
  return <div className="host-explorer">
    <div className="host-breadcrumb">{currentWorkspace?.name || currentWorkspace?.wsName} / {t('host_explorer.title')}</div>
    <header className="host-heading"><h1>{t('host_explorer.title')}</h1><span className="host-muted">{t('shell.hosts_description')}</span></header>
    <div className="host-toolbar">
      <Input allowClear prefix={<SearchOutlined />} aria-label={t('search_host_ip')} placeholder={t('search_host_ip')} value={search} onChange={event => setSearch(event.target.value)} onPressEnter={refresh} />
      <Button icon={<FilterOutlined />} onClick={() => setCollapsed(prev => !prev)}>{t(collapsed ? 'host_explorer.show_filters' : 'host_explorer.hide_filters')}</Button>
      <Button onClick={() => { setDraft(conditions.map(item => ({ ...item, value: [...item.value] }))); setDraftRelation(relation); setAdvanced(true) }}>{t('host_explorer.advanced')}</Button>
      <div className="host-toolbar-spacer" /><Button icon={<ReloadOutlined />} onClick={refresh} loading={pageLoading}>{t('refresh')}</Button><AdditionColumnOptions onValueChange={setColumnVisibility} />
    </div>
    <div className="host-conditions">
      {conditions.map((item, index) => <Tag closable key={index} onClose={() => setConditions(prev => prev.filter((_, i) => i !== index))}>{fieldLabel(item.field, t)} {item.operator} {item.value.join(', ')}</Tag>)}
      {(conditions.length > 0 || search) && <Button type="link" size="small" onClick={() => { setSearch(''); setConditions([]); setRelation('and') }}>{t('host_explorer.clear')}</Button>}
      <span className="host-muted">{t('host_explorer.relation_' + relation)}</span>
    </div>
    <div className="host-list-layout">
      {!collapsed && <HostFilters workspaceUUID={currentWorkspace?.uuid} revision={revision} key={currentWorkspace?.uuid} search={debouncedSearch} conditions={conditions} relation={relation} onChange={changeFacet} storageKey={'dca-host-facets:' + account.email + ':' + currentWorkspace?.uuid} />}
      <section className="host-table-panel">
        <div className="host-table-heading"><strong>{t('host_explorer.matches', { count: total })}</strong><div className="host-table-actions">
          <Dropdown trigger={['click']} menu={{ selectable: true, selectedKeys: [sortKey], items: sortOptions.map(({ key, label }) => ({ key, label })),
            onClick: ({ key }) => {
              const option = sortOptions.find(item => item.key === key)
              if (option && key !== sortKey) changeSort({ sortBy: option.sortBy, sortOrder: option.sortOrder })
            } }}><Button size="small" aria-label={t('host_explorer.sort_menu')} title={t('host_explorer.sort_hint')} icon={<SortAscendingOutlined />}>
              {t('host_explorer.sort_current', { value: sortLabel })} <DownOutlined />
            </Button></Dropdown>
          <Dropdown trigger={['click']} menu={{ items: [
          { key: 'restart', label: t('host_explorer.bulk_restart'), disabled: !isAdmin || !selected.length },
          { key: 'upgrade', label: t('host_explorer.bulk_upgrade'), disabled: !isAdmin || !selected.length }
        ], onClick: ({ key }) => startOperation(key as 'restart' | 'upgrade', selected) }}><Button type="primary" disabled={!selected.length || !isAdmin || pageLoading || search !== debouncedSearch || failed}>{t('batch_operation')}</Button></Dropdown></div></div>
        {selected.length > 0 && <div className="host-selection" role="status"><span>{t(allSelected ? 'host_explorer.selected_snapshot' : 'host_explorer.selected', { count: selected.length })}</span>
          {!allSelected && total > selected.length && <Button type="link" loading={resolving} onClick={selectAll}>{t('host_explorer.select_matching', { count: total })}</Button>}
          <Button type="link" onClick={resetSelection}>{t('host_explorer.clear_selection')}</Button>
        </div>}
        {failed && <div role="alert" className="host-query-error">{t(queryError)} <Button type="link" onClick={refresh}>{t('refresh')}</Button></div>}
        <Table<IDatakit> rowKey="id" size="middle" tableLayout="fixed" loading={pageLoading} dataSource={failed || !pageReady ? [] : rows} columns={columns} scroll={{ x: tableWidth }} rowSelection={{
          selectedRowKeys: selected.map(host => host.id), preserveSelectedRowKeys: true,
          getCheckboxProps: () => ({ disabled: pageLoading || search !== debouncedSearch || failed }),
          onChange: keys => { selectionGeneration.current++; const all = new Map([...selected, ...rows].map(host => [host.id, host])); setSelected(keys.map(key => all.get(String(key))).filter(Boolean) as IDatakit[]); setAllSelected(false) }
        }} pagination={{ current: page.pageIndex, pageSize: page.pageSize, total, showSizeChanger: true, pageSizeOptions: [5, 10, 20, 50, 100], onChange: (pageIndex, pageSize) => setPage({ pageIndex, pageSize }), showTotal: count => t('total_datakit', { count }) }} />
      </section>
    </div>
    <Modal width={760} open={advanced} title={t('host_explorer.advanced')} onCancel={() => setAdvanced(false)} onOk={() => { setConditions(draft.filter(item => item.field && item.operator && item.value.length > 0)); setRelation(draftRelation); setAdvanced(false) }}>
      <Space><span>{t('match_below')}</span><Select value={draftRelation} options={[{ value: 'and', label: t('all') }, { value: 'or', label: t('any') }]} onChange={setDraftRelation} /><span>{t('condition')}</span></Space>
      {draft.map((item, index) => <div className="advanced-host-condition" key={index}>
        <Input placeholder={t('host_explorer.field_example')} value={item.field} onChange={event => setDraft(prev => prev.map((v, i) => i === index ? { ...v, field: event.target.value, value: [] } : v))} />
        <Select value={item.operator} style={{ width: 130 }} options={['in', 'not_in', 'match', 'not_match'].map(value => ({ value, label: value }))} onChange={value => setDraft(prev => prev.map((v, i) => i === index ? { ...v, operator: value } : v))} />
        <Select mode="tags" style={{ minWidth: 200 }} value={item.value} placeholder={t('input_value')} onChange={value => setDraft(prev => prev.map((v, i) => i === index ? { ...v, value } : v))} />
        <Button onClick={() => setDraft(prev => prev.filter((_, i) => i !== index))}>{t('delete')}</Button>
        {item.field && item.operator === 'in' && <FacetValues workspaceUUID={currentWorkspace?.uuid} field={item.field} search={debouncedSearch} conditions={draft} relation={draftRelation} onChange={(_, value) => setDraft(prev => prev.map((v, i) => i === index ? { ...v, value } : v))} />}
      </div>)}
      <Button icon={<PlusOutlined />} onClick={() => setDraft(prev => [...prev, { field: '', operator: 'in', value: [] }])}>{t('add_filter')}</Button>
    </Modal>
    {operation && <BulkHostOperation hosts={operation.hosts} operation={operation.type} versions={latestDatakitVersions} onClose={() => { setOperation(undefined); resetSelection(); refresh() }} />}
  </div>
}
