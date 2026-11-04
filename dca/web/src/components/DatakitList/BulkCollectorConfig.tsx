import { useEffect, useRef, useState } from 'react'
import { Alert, Button, Checkbox, Descriptions, Form, Input, Modal, Progress, Radio, Select, Space, Steps, Table, Tabs, Tag, Typography } from 'antd'
import { useTranslation } from 'react-i18next'
import toml from 'toml'
import { IDatakit } from 'src/store/type'
import { useCanManageDatakit } from 'src/hooks/useIsAdmin'
import DCAEditor from '../DCAEditor/DCAEditor'
import { BulkConfigError, ReviewContentCache, CollectorCatalog, ConfigApply, ConfigOperation, ConfigResource, ConfigTargetResult, ConfigTask, ConfigTaskInfo, configDiff, configRequest, readCollectorCatalog, readCollectorConfig, readSNMPProfile, readSNMPProfileCatalog, readSNMPProfileTemplate, validateSNMPProfile } from 'src/api/bulkConfig'
import './BulkCollectorConfig.scss'

type Target = { host_id: string, name: string, container?: boolean }
type Review = Target & { content: string, revision?: string, error?: string }
const terminal = (state: string) => ['succeeded', 'failed', 'unconfirmed'].includes(state)

export default function BulkCollectorConfig({ hosts, history = false, profile = false, onClose }: { hosts: IDatakit[], history?: boolean, profile?: boolean, onClose: () => void }) {
  const { t } = useTranslation()
  const canManage = useCanManageDatakit()
  const [targets, setTargets] = useState<Target[]>(() => hosts.map(host => ({ host_id: host.conn_id || '', name: host.host_name, container: host.run_in_container })))
  const [view, setView] = useState<'edit' | 'review' | 'result' | 'history'>(history ? 'history' : 'edit')
  const [operation, setOperation] = useState<ConfigOperation>('update')
  const [resource, setResource] = useState<ConfigResource>(profile ? 'snmp_profile' : 'collector_config')
  const isProfile = resource === 'snmp_profile'
  const [profileTemplate, setProfileTemplate] = useState('')
  const [input, setInput] = useState('')
  const [file, setFile] = useState('')
  const [source, setSource] = useState(() => hosts.find(host => host.conn_id && !host.run_in_container)?.conn_id || '')
  const [catalog, setCatalog] = useState<CollectorCatalog>()
  const [catalogLoading, setCatalogLoading] = useState(false)
  const [catalogRevision, setCatalogRevision] = useState(0)
  const [draftLoading, setDraftLoading] = useState(false)
  const [content, setContent] = useState('')
  const [apply, setApply] = useState<ConfigApply>('save')
  const [review, setReview] = useState<Review[]>([])
  const [diffHost, setDiffHost] = useState('')
  const [ack, setAck] = useState(false)
  const [deleteName, setDeleteName] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [task, setTask] = useState<ConfigTaskInfo>()
  const [results, setResults] = useState<ConfigTargetResult[]>([])
  const [resultsLoading, setResultsLoading] = useState(true)
  const [resultRevision, setResultRevision] = useState(0)
  const [tasks, setTasks] = useState<ConfigTaskInfo[]>([])
  const [resultPage, setResultPage] = useState(1)
  const [historyPage, setHistoryPage] = useState(1)
  const [historyGroup, setHistoryGroup] = useState('all')
  const [historyRevision, setHistoryRevision] = useState(0)
  const lifetime = useRef(new AbortController())
  const submitKey = useRef('')
  const submittedDraft = useRef<{ id: string, content: string }>()
  const submitted = useRef(false)
  const drafts = useRef<Record<string, string>>({})
  const desiredSelection = useRef<{ input: string, file: string, content?: string }>()
  const taskID = task?.task.id
  const text = (key: string, values?: Record<string, unknown>) => t('bulk_config.' + key, values || {})
  const errorText = (value: unknown) => value instanceof BulkConfigError ? t('bulk_config.errors.' + value.code, { defaultValue: value.message }) : text('network_error')
  const status = (value: string) => <Tag color={value === 'succeeded' ? 'success' : ['failed', 'unconfirmed'].includes(value) ? 'warning' : undefined}>{text('states.' + value)}</Tag>
  const hostName = (id: string) => targets.find(target => target.host_id === id)?.name || id
  const choices = catalog?.collectors.filter(item => operation === 'create' ? !!item.sample_config : item.files.length > 0) || []
  const collector = choices.find(item => item.name === input)
  const draftKey = (name: string, filename: string, template = profileTemplate) => [resource, source, operation, name, operation === 'create' ? '' : filename, isProfile ? template : ''].join('/')
  const filePath = (name: string, filename: string, kind = resource) => `conf.d/${name}/${kind === 'snmp_profile' ? 'extra_profiles/' : ''}${filename}`
  const readFile = (host: string, signal?: AbortSignal) => isProfile ? readSNMPProfile(host, file, signal) : readCollectorConfig(host, input, file, signal)
  const newFilename = (name: string, n = 1) => `${name}${isProfile ? '-profile' : ''}-batch${n > 1 ? '-' + n : ''}.${isProfile ? 'yaml' : 'conf'}`
  useEffect(() => {
    const controller = new AbortController()
    lifetime.current = controller
    return () => controller.abort()
  }, [])
  useEffect(() => {
    if (source && targets.some(target => target.host_id === source)) return
    setSource(targets.find(target => target.host_id && !target.container)?.host_id || '')
  }, [targets, source])
  useEffect(() => {
    if (!source || view !== 'edit') return
    const controller = new AbortController()
    setCatalog(undefined); setCatalogLoading(true); setError('')
    const fetchCatalog = isProfile ? readSNMPProfileCatalog : readCollectorCatalog
    fetchCatalog(source, controller.signal).then(value => {
      if (!controller.signal.aborted) setCatalog(value)
    }).catch(value => { if (!controller.signal.aborted) { setContent(''); setError(errorText(value)) } })
      .finally(() => { if (!controller.signal.aborted) setCatalogLoading(false) })
    return () => controller.abort()
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [source, catalogRevision, view, resource])
  useEffect(() => {
    if (view !== 'edit' || !catalog || catalog.host_id !== source || !targets.some(target => target.host_id === source)) return
    const available = catalog.collectors.filter(item => operation === 'create' ? !!item.sample_config : item.files.length > 0)
    const desired = desiredSelection.current
    desiredSelection.current = undefined
    const selected = available.find(item => item.name === (desired?.input || input)) || (!desired ? available[0] : undefined)
    setInput(selected?.name || ''); setContent(''); setError('')
    if (!selected) { setFile(''); return }
    let filename = desired?.file || (operation === 'create' ? '' : selected.files.includes(file) ? file : selected.files[0])
    if (operation === 'create' && !filename) {
      filename = newFilename(selected.name)
      for (let n = 2; selected.files.includes(filename); n++) filename = newFilename(selected.name, n)
    }
    if (operation !== 'create' && desired && !selected.files.includes(filename)) { setFile(''); setError(text('selected_file_missing')); return }
    setFile(filename || '')
    if (desired?.content !== undefined) drafts.current[draftKey(selected.name, filename)] = desired.content
    // Selection changes are explicit; editing the draft does not reset it.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [catalog, operation, view])
  useEffect(() => {
    if (view !== 'edit') return
    if (!targets.some(target => target.host_id === source)) return
    if (!catalog || catalog.host_id !== source || !input || !file || operation === 'delete') { setContent(''); return }
    const cached = drafts.current[draftKey(input, file)]
    if (cached !== undefined) { setContent(cached); return }
    if (operation === 'create' && !(isProfile && profileTemplate)) { setContent(catalog.collectors.find(item => item.name === input)?.sample_config || ''); return }
    const controller = new AbortController()
    setContent(''); setDraftLoading(true); setError('')
    const reading = isProfile && profileTemplate ? readSNMPProfileTemplate(source, profileTemplate, controller.signal) : readFile(source, controller.signal)
    reading
      .then(value => { if (!controller.signal.aborted) setContent(value.content || '') })
      .catch(value => { if (!controller.signal.aborted) setError(errorText(value)) })
      .finally(() => { if (!controller.signal.aborted) setDraftLoading(false) })
    return () => { controller.abort(); setDraftLoading(false) }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [catalog, source, input, file, operation, view, resource, profileTemplate])
  useEffect(() => {
    if (view !== 'history') return
    let active = true, timer: ReturnType<typeof setTimeout>
    const controller = new AbortController()
    setError(''); setBusy(true)
    const poll = async () => {
      try {
        const value = await configRequest<ConfigTaskInfo[]>(`/tasks?limit=20&offset=${(historyPage - 1) * 20}${historyGroup === 'all' ? '' : '&state=' + historyGroup}`, { signal: controller.signal })
        if (active) { setTasks(value); setError('') }
      } catch (value) { if (active) setError(errorText(value)) }
      finally { if (active) { setBusy(false); timer = setTimeout(poll, 3000) } }
    }
    poll()
    return () => { active = false; controller.abort(); clearTimeout(timer) }
    // Translation changes must not discard an in-flight task or draft.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [view, historyPage, historyGroup, historyRevision])
  useEffect(() => {
    if (view !== 'result' || !taskID) return
    let active = true, timer: ReturnType<typeof setTimeout>
    const controller = new AbortController()
    setResultsLoading(true)
    const poll = async () => {
      try {
        const [info, rows] = await Promise.all([
          configRequest<ConfigTaskInfo>('/tasks/' + taskID, { signal: controller.signal }),
          configRequest<ConfigTargetResult[]>(`/tasks/${taskID}/targets?limit=20&offset=${(resultPage - 1) * 20}`, { signal: controller.signal }),
        ])
        if (!active) return
        setTask(info); setResults(rows); setError('')
        if (info.task.state === 'completed') return
      } catch (value) { if (active) setError(errorText(value)) }
      finally { if (active) setResultsLoading(false) }
      if (active) timer = setTimeout(poll, 2000)
    }
    poll()
    return () => { active = false; controller.abort(); clearTimeout(timer) }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [view, taskID, resultPage, resultRevision])
  const validate = () => {
    if (!targets.length || targets.length > 5000) throw new BulkConfigError('targets.invalid', text('targets_invalid'))
    const pattern = isProfile ? /^[a-zA-Z0-9_][a-zA-Z0-9_.-]*\.yaml$/ : /^[a-zA-Z0-9_][a-zA-Z0-9_.-]{0,127}\.conf$/
    if (!/^[a-zA-Z0-9_][a-zA-Z0-9_-]{0,127}$/.test(input) || !pattern.test(file) || (isProfile && file.length > 128)) throw new BulkConfigError('file.invalid', text(isProfile ? 'profile_file_invalid' : 'file_invalid'))
    if (operation !== 'delete') {
      if (!content.trim()) throw new BulkConfigError('content.empty', text('content_empty'))
      if (new TextEncoder().encode(content).length > 1024 * 1024) throw new BulkConfigError('content.too_large', text('content_too_large'))
      if (isProfile) return // Each DK validates YAML and its own inheritance graph during precheck.
      let parsed
      try { parsed = toml.parse(content) } catch { throw new BulkConfigError('content.syntax', text('content_syntax')) }
      if (Object.keys(parsed).length !== 1 || !parsed.inputs || Object.keys(parsed.inputs).length !== 1 || !parsed.inputs[input]) throw new BulkConfigError('content.mismatch', text('content_mismatch', { input }))
    }
  }
  const readFirst = async () => {
    if (!source || !input || !file) { setError(text('choose_file')); return }
    setBusy(true); setError('')
    try { const value = await readFile(source, lifetime.current.signal); delete drafts.current[draftKey(input,file)]; delete drafts.current[draftKey(input,file,'')]; setProfileTemplate(''); setContent(value.content || '') }
    catch (value) { setContent(''); setError(errorText(value)) }
    finally { setBusy(false) }
  }
  const precheck = async () => {
    setError('')
    try { validate() } catch (value) { setError(errorText(value)); return }
    setBusy(true); setAck(false); setDeleteName(''); submitKey.current = ''
    const checked: Review[] = new Array(targets.length)
    const bodies = new ReviewContentCache()
    let cursor = 0, capacityReached = false
    await Promise.all(Array.from({ length: Math.min(5, targets.length) }, async () => {
      while (cursor < targets.length && !lifetime.current.signal.aborted) {
        const index = cursor++, target = targets[index]
        let row: Review = { ...target, content: '' }
        if (capacityReached) row.error = errorText(new BulkConfigError('review.capacity', 'Precheck content limit reached.'))
        else if (!target.host_id || target.container) row.error = text(target.container ? 'container' : 'identity_missing')
        else {
          try {
            const current = await readFile(target.host_id, lifetime.current.signal)
            if (operation === 'create') row.error = text('already_exists')
            else { row.content = bodies.retain(current.content || ''); row.revision = current.revision }
          } catch (value) {
            if (value instanceof BulkConfigError && value.code === 'review.capacity') capacityReached = true
            if (!(operation === 'create' && value instanceof BulkConfigError && value.code === (isProfile ? 'snmp.profile.not_found' : 'collector.config.not_found'))) row.error = errorText(value)
          }
          if (isProfile && !row.error) {
            try { await validateSNMPProfile(target.host_id, operation, file, content, lifetime.current.signal) }
            catch (value) { row.error = errorText(value) }
          }
        }
        checked[index] = row
      }
    }))
    if (lifetime.current.signal.aborted) return
    setReview(checked); setDiffHost(checked.find(row => !row.error)?.host_id || ''); setView('review'); setBusy(false)
  }
  const submit = async () => {
    if (submitted.current || !canManage || !ack || !review.length || review.some(row => row.error) || (operation === 'delete' && deleteName !== file)) return
    submitted.current = true; setBusy(true); setError('')
    try {
      if (!submitKey.current) submitKey.current = Array.from(crypto.getRandomValues(new Uint8Array(16)), value => value.toString(16).padStart(2, '0')).join('')
      const created = await configRequest<ConfigTask>('/tasks', { method: 'POST', key: submitKey.current, signal: lifetime.current.signal,
        body: { ...(isProfile ? { resource } : {}), operation, input, file_name: file, ...(operation !== 'delete' ? { content } : {}), apply,
          targets: review.map(row => ({ host_id: row.host_id, ...(operation !== 'create' ? { revision: row.revision } : {}) })) } })
      submittedDraft.current = { id: created.id, content }
      setTask({ task: created, resource, operation, input, file_name: file, apply }); setResults([]); setResultsLoading(true); setResultPage(1); setView('result')
    } catch (value) { setError(errorText(value)) }
    finally { submitted.current = false; setBusy(false) }
  }
  const changeTaskState = async () => {
    if (!task) return
    setBusy(true); setError('')
    try { const updated = await configRequest<ConfigTask>(`/tasks/${task.task.id}/${task.task.state === 'paused' ? 'resume' : 'pause'}`, { method: 'POST', signal: lifetime.current.signal }); setTask({ ...task, task: updated }) }
    catch (value) { setError(errorText(value)) }
    finally { setBusy(false) }
  }
  const retryFailed = async () => {
    if (!task || task.task.state !== 'completed') return
    setBusy(true); setError('')
    try {
      const failed: ConfigTargetResult[] = []
      for (let offset = 0; ; offset += 200) {
        const rows = await configRequest<ConfigTargetResult[]>(`/tasks/${task.task.id}/targets?limit=200&offset=${offset}`, { signal: lifetime.current.signal })
        failed.push(...rows.filter(row => row.state === 'failed' && row.config_status !== 'succeeded'))
        if (rows.length < 200) break
      }
      if (!failed.length) { setError(text('no_retry')); return }
      setTargets(failed.map(row => ({ host_id: row.host_id, name: row.host_name || hostName(row.host_id) })))
      const draft = submittedDraft.current?.id === task.task.id ? submittedDraft.current.content : undefined
      desiredSelection.current = { input: task.input, file: task.file_name, content: draft }
      setResource(task.resource || 'collector_config')
      setProfileTemplate('')
      setOperation(task.operation as ConfigOperation); setInput(task.input); setFile(task.file_name); setApply(task.apply); setCatalogRevision(value => value + 1)
      // Historical task bodies are never fetched into the browser. Review a new
      // draft, including after a partial success, before creating another task.
      setContent(submittedDraft.current?.id === task.task.id ? submittedDraft.current.content : ''); setReview([]); setAck(false); submitKey.current = ''; setView('edit')
    } catch (value) { setError(errorText(value)) }
    finally { setBusy(false) }
  }
  const blocked = review.filter(row => row.error)
  const current = review.find(row => row.host_id === diffHost && !row.error)
  const diff = configDiff(current?.content || '', operation === 'delete' ? '' : content)
  const total = task?.counts?.reduce((count, item) => count + item.count, 0) || 0
  const finished = task?.counts?.filter(item => terminal(item.state)).reduce((count, item) => count + item.count, 0) || 0
  const countState = (state: string) => task?.counts?.find(item => item.state === state)?.count || 0
  const stageStatus = (value: string, state: string) => status(value === 'pending' && terminal(state) ? 'skipped' : value)
  const taskProgress = (info: ConfigTaskInfo) => {
    const counts = info.counts || []
    const total = counts.reduce((sum, item) => sum + item.count, 0)
    const done = counts.filter(item => terminal(item.state)).reduce((sum, item) => sum + item.count, 0)
    const count = (state: string) => counts.find(item => item.state === state)?.count || 0
    const succeeded = count('succeeded'), failed = count('failed'), unconfirmed = count('unconfirmed')
    return <div className="bulk-config-task-progress">
      <div className="bulk-config-toolbar"><Typography.Text>{text('processed', { finished: done, total })}</Typography.Text><Typography.Text type="secondary">{total ? Math.round(done / total * 100) : 0}%</Typography.Text></div>
      <Progress aria-label={text('execution_progress')} aria-valuenow={total ? Math.round(done / total * 100) : 0} percent={total ? done / total * 100 : 0} success={{ percent: total ? succeeded / total * 100 : 0 }} showInfo={false} size="small" status={info.task.state === 'active' ? 'active' : 'normal'} strokeColor={failed || unconfirmed ? '#faad14' : undefined} />
      <Typography.Text type={failed || unconfirmed ? 'warning' : 'secondary'}>{text('task_summary', { succeeded, failed, unconfirmed })}</Typography.Text>
    </div>
  }
  const close = () => onClose()
  return <Modal className="bulk-collector-config" width={1040} style={{ top: 24 }} open title={text(view === 'history' ? 'history' : isProfile ? 'profile_title' : 'title')} onCancel={close} maskClosable={false}
    footer={<Space wrap>
      <Button onClick={close}>{t('close')}</Button>
      {view === 'edit' && <Button type="primary" loading={busy || catalogLoading || draftLoading} disabled={busy || catalogLoading || draftLoading || !canManage || !targets.length || !input || !file || (operation !== 'delete' && !content.trim())} onClick={precheck}>{text('precheck')}</Button>}
      {view === 'review' && <><Button disabled={busy} onClick={() => { setView('edit'); setError(''); setAck(false) }}>{text('back_edit')}</Button><Button danger={operation === 'delete'} type="primary" loading={busy} disabled={!canManage || !ack || !!blocked.length || !review.length || (operation === 'delete' && deleteName !== file)} onClick={submit}>{text('submit')}</Button></>}
    </Space>}>
    <div className="bulk-config-toolbar bulk-config-scope"><div className="bulk-config-scope-hosts"><Typography.Text type="secondary">{view === 'history' ? text('batch_hint') : text('scope', { count: view === 'result' ? total : targets.length })}</Typography.Text>{view === 'edit' && <div className="bulk-config-targets">{targets.map((target, index) => <Tag key={target.host_id || index}>{target.name}</Tag>)}</div>}</div><Space>{view === 'history' && <Button size="small" loading={busy} onClick={() => setHistoryRevision(value => value + 1)}>{text('refresh_tasks')}</Button>}{(view !== 'history' || targets.length > 0) && <Button size="small" disabled={busy} onClick={() => { setError(''); setView(view === 'history' ? 'edit' : 'history') }}>{text(view === 'history' ? 'back_edit' : view === 'result' ? 'back_history' : 'history')}</Button>}</Space></div>
    {error && <Alert type="error" showIcon message={error} />}
    {view !== 'history' && <Steps size="small" current={view === 'edit' ? 0 : view === 'review' ? 1 : 2} items={['edit', 'review', 'result'].map(key => ({ title: text(key) }))} />}
    {view === 'edit' && <>
      <Space wrap><Typography.Text>{text('resource')}</Typography.Text><Select aria-label={text('resource')} value={resource} disabled={busy} onChange={value => { setResource(value); setProfileTemplate(''); setCatalog(undefined); setInput(''); setFile(''); setContent(''); setError(''); desiredSelection.current = undefined }} options={(['collector_config', 'snmp_profile'] as const).map(value => ({ value, label: text('resources.' + value) }))} />{isProfile && <Typography.Text type="secondary">{text('profile_scope')}</Typography.Text>}</Space>
      <div className="bulk-config-toolbar bulk-config-source"><Space wrap><Typography.Text>{text('source')}</Typography.Text><Select aria-label={text('source')} value={source || undefined} disabled={busy} onChange={value => { setInput(''); setFile(''); setContent(''); setProfileTemplate(''); setSource(value) }} options={targets.filter(target => target.host_id && !target.container).map(target => ({ value: target.host_id, label: target.name }))} /><Button size="small" disabled={busy || catalogLoading} onClick={() => setCatalogRevision(value => value + 1)}>{text('refresh_catalog')}</Button></Space><Typography.Text type="secondary">{text('source_hint')}</Typography.Text></div>
      <Form layout="vertical"><div className="bulk-config-fields">
        <Form.Item label={text('operation')}><Select aria-label={text('operation')} value={operation} disabled={busy} onChange={value => { setProfileTemplate(''); setOperation(value) }} options={(['create', 'update', 'delete'] as const).map(value => ({ value, label: text('operations.' + value) }))} /></Form.Item>
        <Form.Item label={text(isProfile ? 'profile_category' : 'input')}>{isProfile ? <Typography.Text>{text('custom_profiles')}</Typography.Text> : <Select showSearch aria-label={text('input')} placeholder={text('choose_collector')} value={input || undefined} loading={catalogLoading} disabled={busy || catalogLoading} onChange={value => { setInput(value); const selected = choices.find(item => item.name === value); setFile(operation === 'create' ? newFilename(value) : selected?.files[0] || ''); setError('') }} options={choices.map(item => ({ value: item.name, label: `${item.name}${operation === 'create' ? '' : ' · '+item.files.length+' '+text('files_unit')}` }))} />}</Form.Item>
        <Form.Item label={text('file')}>{operation === 'create' ? <Input aria-label={text('file')} value={file} disabled={busy} onChange={event => { setFile(event.target.value); setError('') }} /> : <Select showSearch aria-label={text('file')} placeholder={text('choose_file')} value={file || undefined} disabled={busy || catalogLoading || !input} onChange={value => { setProfileTemplate(''); setFile(value); setError('') }} options={(collector?.files || []).map(value => ({ value, label: value }))} />}</Form.Item>
      </div>
      {isProfile && operation !== 'delete' && <Form.Item label={text('profile_template')} extra={text(operation === 'create' ? 'profile_template_create_hint' : 'profile_template_update_hint')}><Select showSearch aria-label={text('profile_template')} value={profileTemplate} disabled={busy || catalogLoading || !input} loading={draftLoading} onChange={value => { setProfileTemplate(value); setError(''); if (operation === 'create' && value) setFile(value) }} options={[{ value: '', label: text(operation === 'create' ? 'profile_template_basic' : 'profile_template_current') }, ...(catalog?.profile_templates || []).map(name => ({ value: name, label: name }))]} /></Form.Item>}
      {!catalogLoading && catalog && !choices.length && <Alert type="info" message={text('no_configurations')} showIcon />}
      {operation === 'delete' && input && file && <Typography.Text code>{filePath(input, file)}</Typography.Text>}
      {operation !== 'delete' && <div className="bulk-config-code"><div className="bulk-config-toolbar bulk-config-editor-heading"><div className="bulk-config-editor-label"><Typography.Text>{text(isProfile ? 'profile_content' : 'content')}</Typography.Text>{input && file && <Typography.Text code>{filePath(input, file)}</Typography.Text>}</div>{operation !== 'create' && <Button size="small" disabled={busy || draftLoading || !input || !file} onClick={readFirst}>{text('reload_file')}</Button>}</div><div className="bulk-config-editor"><DCAEditor focusOnEdit={false} value={content} setValue={value => { setContent(value); drafts.current[draftKey(input,file)] = value; setError('') }} ariaLabel={text(isProfile ? 'profile_content' : 'content')} editorOptions={{ mode: isProfile ? 'yaml' : 'toml', readOnly: busy || catalogLoading || draftLoading || !input || !file }} /></div></div>}
      {operation !== 'delete' && input && file && !content.trim() && !catalogLoading && !draftLoading && <Typography.Paragraph type="secondary">{text('content_empty')}</Typography.Paragraph>}
      <Form.Item className="bulk-config-apply" label={text('apply')} extra={text(isProfile && apply !== 'save' ? 'profile_reload_hint' : 'effect_hints.' + apply)}><Radio.Group value={apply} disabled={busy} onChange={event => setApply(event.target.value)}>{(['save', 'reload', 'restart'] as const).map(value => <Radio key={value} value={value}>{text('effects.' + value)}</Radio>)}</Radio.Group></Form.Item>
      </Form>
      <Alert className="bulk-config-notice" type={operation === 'delete' ? 'error' : 'warning'} showIcon message={text(operation === 'delete' ? 'delete_warning' : operation === 'create' ? 'create_warning' : 'replace_warning')} description={text(isProfile ? 'profile_strategy' : 'strategy')} />
    </>}
    {view === 'review' && <>
      <Alert type={blocked.length ? 'warning' : 'success'} showIcon message={text('checked', { ready: review.length - blocked.length, blocked: blocked.length })} description={text('revision_guard')} action={blocked.length ? <Button disabled={busy} onClick={() => { const ready = review.filter(row => !row.error); setReview(ready); setTargets(ready); setDiffHost(ready[0]?.host_id || ''); setAck(false); if (!ready.length) setView('edit') }}>{text('remove_blocked')}</Button> : undefined} />
      <Table<Review> rowKey={row => row.host_id || row.name} size="small" dataSource={review} pagination={{ pageSize: 8, hideOnSinglePage: true }} columns={[
        { title: t('host_name'), dataIndex: 'name' }, { title: t('status_text'), render: (_, row) => row.error ? <Typography.Text type="danger">{row.error}</Typography.Text> : <Tag color="success">{text('ready')}</Tag> },
        { title: text('diff'), render: (_, row) => <Button size="small" type="link" disabled={!!row.error} onClick={() => setDiffHost(row.host_id)}>{text(row.host_id === diffHost ? 'viewing' : 'view_diff')}</Button> },
      ]} />
      {current && <><Typography.Title level={5}>{current.name} · {file}</Typography.Title><div className="bulk-config-diff">
        <section><Typography.Text type="secondary">{text('before')}</Typography.Text><pre>{diff.prefix}<span className="bulk-config-removed">{diff.before}</span>{diff.suffix}{!current.content && text('absent')}</pre></section>
        <section><Typography.Text type="secondary">{text('after')}</Typography.Text><pre>{diff.prefix}<span className="bulk-config-added">{diff.after}</span>{diff.suffix}{operation === 'delete' && text('deleted')}</pre></section>
      </div></>}
      <Descriptions size="small" column={1} items={[{ key: 'apply', label: text('apply'), children: text('effects.' + apply) }]} />
      {apply === 'restart' && <Alert type="warning" message={text('restart_warning')} showIcon />}
      {operation === 'delete' && <Form layout="vertical"><Form.Item label={text('delete_confirm')}><Input aria-label={text('delete_confirm')} placeholder={file} value={deleteName} onChange={event => setDeleteName(event.target.value)} /></Form.Item></Form>}
      <Checkbox checked={ack} disabled={busy || !!blocked.length || !review.length} onChange={event => setAck(event.target.checked)}>{text('ack', { count: review.length })}</Checkbox>
    </>}
    {view === 'result' && task && <>
      <div className="bulk-config-toolbar"><Typography.Text copyable>{task.task.id}</Typography.Text><Button size="small" loading={resultsLoading} onClick={() => setResultRevision(value => value + 1)}>{text('refresh_results')}</Button>{task.task.state !== 'completed' && <Button disabled={busy || !canManage} onClick={changeTaskState}>{text(task.task.state === 'paused' ? 'resume' : 'pause')}</Button>}</div>
      <Alert type={countState('failed') || countState('unconfirmed') ? 'warning' : task.task.state === 'completed' ? 'success' : 'info'} showIcon message={text('progress', { finished, total, state: text('task_states.' + task.task.state), succeeded: countState('succeeded'), failed: countState('failed'), unconfirmed: countState('unconfirmed') })} description={text(task.task.state === 'paused' ? 'paused_hint' : 'result_hint')} />
      {taskProgress(task)}
      <Typography.Paragraph>{text('operations.' + task.operation)}{task.input && ` · ${filePath(task.input, task.file_name, task.resource || 'collector_config')} · ${text('effects.' + task.apply)}`}</Typography.Paragraph>
      <Table<ConfigTargetResult> rowKey="host_id" size="small" loading={resultsLoading} dataSource={results} locale={{ emptyText: text(resultsLoading ? 'loading_results' : 'results_unavailable') }} scroll={{ x: 680 }} pagination={{ current: resultPage, pageSize: 20, total, hideOnSinglePage: true, showSizeChanger: false, onChange: page => { setResultsLoading(true); setResultPage(page) } }} columns={[
        { title: t('host_name'), render: (_, row) => <Typography.Text title={row.host_id}>{row.host_name || hostName(row.host_id)}</Typography.Text> },
        { title: text('file_stage'), render: (_, row) => stageStatus(row.config_status, row.state) }, { title: text('apply_stage'), render: (_, row) => stageStatus(row.apply_status, row.state) },
        { title: t('status_text'), render: (_, row) => status(row.state) }, { title: text('reason'), render: (_, row) => row.error_code ? t('bulk_config.errors.' + row.error_code, { defaultValue: row.error_code }) : '—' },
      ]} />
      {task.task.state === 'completed' && ['create', 'update', 'delete'].includes(task.operation) && task.counts?.some(item => item.state === 'failed') && <Button loading={busy} disabled={!canManage} onClick={retryFailed}>{text('retry')}</Button>}
    </>}
    {view === 'history' && <>
      <Tabs className="bulk-config-task-tabs" activeKey={historyGroup} onChange={value => { setHistoryGroup(value); setHistoryPage(1); setTasks([]) }} items={['all', 'active', 'paused', 'completed'].map(key => ({ key, label: text('groups.' + key) }))} />
      <Table<ConfigTaskInfo> rowKey={row => row.task.id} loading={busy} size="small" dataSource={tasks} pagination={false} scroll={{ x: 850 }} columns={[
        { title: text('task'), width: 250, render: (_, row) => <div className="bulk-config-task-label"><Typography.Text strong>{text('operations.' + row.operation)} · {row.resource === 'snmp_profile' ? 'SNMP Profile' : row.input}/{row.file_name}</Typography.Text><Typography.Text type="secondary" copyable={{ text: row.task.id }}>{row.task.id.slice(0, 12)}</Typography.Text></div> },
        { title: text('created'), width: 155, render: (_, row) => new Date(row.task.created_at).toLocaleString() },
        { title: t('status_text'), width: 90, render: (_, row) => <Tag color={row.task.state === 'active' ? 'processing' : row.task.state === 'paused' ? 'warning' : undefined}>{text('task_states.' + row.task.state)}</Tag> },
        { title: text('execution_progress'), width: 255, render: (_, row) => taskProgress(row) },
        { title: text('result'), render: (_, row) => <Button type="link" onClick={() => { setTask(row); setResource(row.resource || 'collector_config'); setResults([]); setResultsLoading(true); setResultPage(1); setError(''); setView('result') }}>{text('open_task')}</Button> },
      ]} />
      <Space><Button disabled={busy || historyPage === 1} onClick={() => setHistoryPage(value => value - 1)}>{text('previous')}</Button><Typography.Text>{historyPage}</Typography.Text><Button disabled={busy || tasks.length < 20} onClick={() => setHistoryPage(value => value + 1)}>{text('next')}</Button></Space>
    </>}
  </Modal>
}
