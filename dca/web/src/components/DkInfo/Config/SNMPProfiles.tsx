import { ChangeEvent, useContext, useEffect, useRef, useState } from 'react'
import { Editor } from 'codemirror'
import { ArrowLeftOutlined, CheckCircleFilled, DownOutlined, CopyOutlined, DeleteOutlined, EditOutlined, LockOutlined, PlusOutlined, ReloadOutlined, SearchOutlined, UploadOutlined } from '@ant-design/icons'
import { Alert, Button, Empty, Input, message, Modal, Space, Spin, Tag, Tooltip } from 'antd'
import { useTranslation } from 'react-i18next'
import DCAEditor from 'src/components/DCAEditor/DCAEditor'
import { useCanManageDatakit } from 'src/hooks/useIsAdmin'
import { isContainerMode } from 'src/helper/helper'
import { changeSNMPProfile, getSNMPProfile, getSNMPProfiles, reloadSNMPDatakit, SNMPProfile } from 'src/api/api'
import { DkInfoContext } from '../DkInfo'
import './SNMPProfiles.scss'

type Selection = SNMPProfile & { content: string; revision: string; isNew?: boolean }
const profileTemplate = `# Replace the example sysObjectID with your device's enterprise OID.
extends:
  - generic-router.yaml

sysobjectid:
  - '1.3.6.1.4.1.12345.*'

device:
  vendor: custom
`
const validFileName = /^[a-zA-Z0-9_][a-zA-Z0-9_.-]*\.yaml$/

export default function SNMPProfiles({ onBack, onDirtyChange }: {
  onBack: () => void
  onDirtyChange: (dirty: boolean) => void
}) {
  const { t } = useTranslation()
  const { datakit, datakitStat } = useContext(DkInfoContext)
  const hasPermission = useCanManageDatakit()
  const hasWritePermission = !!datakit && hasPermission && !isContainerMode(datakit)
  const [fileSupport, setFileSupport] = useState<'checking' | 'supported' | 'unsupported'>('checking')
  const [reloadUnsupported, setReloadUnsupported] = useState(false)
  const canWrite = hasWritePermission && fileSupport === 'supported'
  const canReload = canWrite && datakitStat?.snmp_profile_reload_supported === true && !reloadUnsupported
  const [profiles, setProfiles] = useState<SNMPProfile[]>([])
  const [selected, setSelected] = useState<Selection>()
  const [code, setCode] = useState('')
  const [editing, setEditing] = useState(false)
  const [search, setSearch] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [validated, setValidated] = useState(false)
  const [pendingReload, setPendingReload] = useState(false)
  const [create, setCreate] = useState<{ content: string; fileName: string }>()
  const [collapsed, setCollapsed] = useState({ custom: false, builtin: false })
  const request = useRef(0)
  const upload = useRef<HTMLInputElement>(null)
  const editor = useRef<Editor>()
  const dirty = !!selected && editing && (selected.isNew || code !== selected.content)

  const operationError = (err: string, errorCode?: string, reload = false) => {
    if (errorCode === 'invalid.action' || errorCode === 'route.not.found') {
      if (reload) setReloadUnsupported(true)
      else setFileSupport('unsupported')
      setError('')
    } else setError(err)
  }

  useEffect(() => {
    onDirtyChange(!!dirty)
    const beforeUnload = (event: BeforeUnloadEvent) => {
      if (dirty) { event.preventDefault(); event.returnValue = '' }
    }
    window.addEventListener('beforeunload', beforeUnload)
    return () => { window.removeEventListener('beforeunload', beforeUnload); onDirtyChange(false) }
  }, [dirty, onDirtyChange])

  const guard = (action: () => void) => {
    if (!dirty) { action(); return }
    Modal.confirm({ title: t('confirm'), content: t('snmp_profiles.discard'),
      okText: t('snmp_profiles.discard_action'), cancelText: t('cancel'), onOk: action })
  }

  const choose = async (profile: SNMPProfile) => {
    if (!datakit) return
    const id = ++request.current
    setBusy(true); setError('')
    const [err, detail, errorCode] = await getSNMPProfile(datakit, profile)
    if (id !== request.current) return
    setBusy(false)
    if (err || !detail) { operationError(err || t('snmp_profiles.load_failed'), errorCode); return }
    setSelected({ ...profile, ...detail }); setCode(detail.content); setEditing(false); setValidated(false)
  }

  const refresh = async (preferred?: SNMPProfile) => {
    if (!datakit) return
    const id = ++request.current
    setBusy(true); setError('')
    const [err, list, errorCode] = await getSNMPProfiles(datakit)
    if (id !== request.current) return
    setBusy(false)
    if (err || !list) { operationError(err || t('snmp_profiles.load_failed'), errorCode); return }
    setFileSupport('supported'); setReloadUnsupported(false)
    setProfiles(list)
    const next = list.find((p) => p.fileName === preferred?.fileName && p.category === preferred.category) || list[0]
    if (next) await choose(next)
    else { setSelected(undefined); setCode(''); setEditing(false) }
  }

  useEffect(() => {
    const sequence = request
    refresh()
    return () => { ++sequence.current }
    // Each host gets its own keyed manager; obsolete requests never update it.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [datakit?.id])

  const createDraft = () => {
    if (!create || !canWrite) return
    if (!validFileName.test(create.fileName) || create.fileName.length > 128) {
      message.error(t('snmp_profiles.filename_hint')); return
    }
    if (profiles.some((p) => p.category === 'custom' && p.fileName === create.fileName)) {
      message.error(t('snmp_profiles.exists')); return
    }
    const path = profiles.find((p) => p.category === 'custom')?.path.replace(/[^/\\]+$/, '')
      || profiles.find((p) => p.category === 'builtin')?.path.replace(/profiles([/\\])[^/\\]+$/, 'extra_profiles$1')
      || 'conf.d/snmp/extra_profiles/'
    setSelected({ fileName: create.fileName, category: 'custom', path: path + create.fileName,
      content: create.content, revision: '', isNew: true })
    setCode(create.content); setEditing(true); setError(''); setValidated(false); setCreate(undefined)
    setSearch(''); setCollapsed((previous) => ({ ...previous, custom: false }))
  }

  const importFile = async (event: ChangeEvent<HTMLInputElement>) => {
    const file = event.target.files?.[0]
    event.target.value = ''
    if (!file) return
    if (!file.name.endsWith('.yaml') || file.size > 1024 * 1024) {
      message.error(t('snmp_profiles.import_hint')); return
    }
    try {
      const content = await file.text()
      guard(() => setCreate({ fileName: file.name, content }))
    } catch { setError(t('snmp_profiles.import_failed')) }
  }

  const save = async (operation: 'validate' | 'save') => {
    if (!datakit || !selected || !canWrite) return
    setBusy(true); setError(''); setValidated(false)
    const [err, result, errorCode] = await changeSNMPProfile(datakit, { category: 'custom', fileName: selected.fileName,
      content: code, revision: selected.revision, isNew: selected.isNew }, operation)
    setBusy(false)
    if (err) { operationError(err, errorCode); return }
    setValidated(true)
    if (operation === 'save' && result) {
      const saved = { ...selected, content: code, path: result.path, revision: result.revision, isNew: false }
      setSelected(saved); setEditing(false); setPendingReload(true)
      setProfiles((previous) => [...previous.filter((p) => !(p.category === 'custom' && p.fileName === saved.fileName)), saved]
        .sort((a, b) => a.fileName.localeCompare(b.fileName)))
      message.success(t('snmp_profiles.saved'))
    }
  }

  const remove = () => {
    if (!datakit || !selected || !canWrite) return
    Modal.confirm({ title: t('snmp_profiles.delete_title', { name: selected.fileName }),
      content: t('snmp_profiles.delete_hint'), okText: t('snmp_profiles.delete'), cancelText: t('cancel'), okButtonProps: { danger: true },
      onOk: async () => {
        setBusy(true); setError('')
        const [err, , errorCode] = await changeSNMPProfile(datakit, { category: 'custom', fileName: selected.fileName,
          revision: selected.revision }, 'delete')
        setBusy(false)
        if (err) { operationError(err, errorCode); return }
        setPendingReload(true); setSelected(undefined); setCode(''); setEditing(false)
        await refresh()
      } })
  }

  const reload = () => guard(() => {
    if (!datakit || !canReload) return
    Modal.confirm({ title: t('snmp_profiles.reload'), content: t('snmp_profiles.reload_confirm'),
      okText: t('snmp_profiles.reload'), cancelText: t('cancel'), onOk: async () => {
        setBusy(true); setError('')
        const [err, , errorCode] = await reloadSNMPDatakit(datakit)
        setBusy(false)
        if (err) { operationError(err, errorCode, true); return }
        setPendingReload(false); message.success(t('snmp_profiles.reloaded'))
        await refresh(selected)
      } })
  })

  return <div className="snmp-profiles">
    <nav className="profiles-breadcrumb" aria-label={t('shell.breadcrumb')}>
      <span>{t('label.collector_config')}</span><span>/</span><strong>SNMP Profiles</strong>
    </nav>
    <header className="profiles-heading">
      <div><Button type="link" className="profiles-back" icon={<ArrowLeftOutlined />} disabled={busy}
        onClick={() => guard(onBack)}>{t('snmp_profiles.back')}</Button>
        <h2>SNMP Profiles</h2><p>{t('snmp_profiles.description')}</p></div>
      <Space wrap>
        <Tooltip title={t('refresh')}><Button aria-label={t('refresh')} icon={<ReloadOutlined />} disabled={busy}
          onClick={() => guard(() => { refresh(selected) })} /></Tooltip>
        {hasWritePermission && <><input ref={upload} type="file" accept=".yaml" hidden aria-label={t('snmp_profiles.import')} onChange={importFile} />
          <Button icon={<UploadOutlined />} disabled={busy || !canWrite} onClick={() => upload.current?.click()}>{t('snmp_profiles.import')}</Button>
          <Button type="primary" icon={<PlusOutlined />} disabled={busy || !canWrite}
            onClick={() => guard(() => setCreate({ fileName: '', content: profileTemplate }))}>{t('snmp_profiles.new')}</Button></>}
      </Space>
    </header>
    <p className="host-muted">{t('snmp_profiles.compatibility_hint')}</p>
    {fileSupport === 'unsupported' ? <Alert type="warning" showIcon message={t('snmp_profiles.unsupported')}
      description={t('snmp_profiles.update_required')} /> : <Alert type="warning" showIcon className="profiles-reload"
      message={t(pendingReload ? 'snmp_profiles.pending_reload' : 'snmp_profiles.reload_hint')}
      action={hasWritePermission && <Button icon={<ReloadOutlined />} disabled={busy || !canReload} onClick={reload}>{t('snmp_profiles.reload')}</Button>} />}
    {fileSupport === 'supported' && (datakitStat?.snmp_profile_reload_supported !== true || reloadUnsupported) && <Alert type="info" showIcon message={t('snmp_profiles.reload_unavailable')}
      description={t('snmp_profiles.update_required')} />}
    {!hasWritePermission && <Alert type="info" showIcon message={t('snmp_profiles.readonly')} />}
    <div className="profiles-workspace" aria-busy={busy}>
      <aside className="profiles-sidebar">
        <Input.Search allowClear placeholder={t('snmp_profiles.search')} aria-label={t('snmp_profiles.search')}
          value={search} onChange={(event) => setSearch(event.target.value)} />
        {(['custom', 'builtin'] as const).map((category) => {
          const visibleProfiles = selected?.isNew ? [selected, ...profiles] : profiles
          const list = visibleProfiles.filter((p) => p.category === category && p.fileName.toLowerCase().includes(search.toLowerCase()))
          return <section key={category}><h3><button type="button" className="profile-group-toggle"
            aria-expanded={!collapsed[category]} onClick={() => setCollapsed((previous) => ({ ...previous, [category]: !previous[category] }))}>
            <span>{t(`snmp_profiles.${category}`)} <small>{list.length}</small></span><DownOutlined rotate={collapsed[category] ? -90 : 180} />
          </button></h3>
            {!collapsed[category] && list.length === 0 && <p className="profiles-empty-group">{t('snmp_profiles.no_files')}</p>}
            {!collapsed[category] && list.map((p) => <button type="button" key={p.fileName} disabled={busy}
              className={`profile-file ${selected?.category === category && selected.fileName === p.fileName ? 'selected' : ''}`}
              aria-pressed={selected?.category === category && selected.fileName === p.fileName}
              onClick={() => {
                if (selected?.category === category && selected.fileName === p.fileName) return
                guard(() => { choose(p) })
              }} title={p.fileName} aria-label={p.fileName}>
              <span>{p.fileName}</span>{category === 'builtin' && <LockOutlined aria-hidden />}</button>)}
          </section>
        })}
      </aside>
      <main className="profiles-detail">
        {selected ? <><div className="profile-toolbar">
          <div className="profile-meta"><strong>{selected.fileName}</strong>
            <Tag>{t(selected.category === 'builtin' ? 'snmp_profiles.builtin_tag' : 'snmp_profiles.custom_tag')}</Tag>
            {dirty && <span className="profile-dirty">● {t('snmp_profiles.unsaved')}</span>}
            <div className="profile-path" title={selected.path}><bdi dir="ltr">{selected.path}</bdi></div></div>
          <Space wrap>
            <Button icon={<SearchOutlined />} disabled={busy} title="Ctrl+F / ⌘F"
              onClick={() => editor.current?.execCommand('findPersistent')}>{t('editor_workspace.find')}</Button>
            {canWrite && editing && <Button disabled={busy} title="Ctrl+H / ⌥⌘F"
              onClick={() => editor.current?.execCommand('replace')}>{t('editor_workspace.replace_action')}</Button>}
            {canWrite && (selected.category === 'builtin' ?
              <Button icon={<CopyOutlined />} disabled={busy} onClick={() => setCreate({ fileName: selected.fileName, content: code })}>
                {t('snmp_profiles.copy')}</Button> : <>
                {editing ? <><Button disabled={busy} onClick={() => save('validate')}>{t('snmp_profiles.validate')}</Button>
                  <Button disabled={busy} onClick={() => guard(() => {
                  if (selected.isNew) { refresh() } else { setCode(selected.content); setEditing(false); setError(''); setValidated(false) }
                })}>{t('cancel')}</Button>
                  <Button type="primary" disabled={busy || !dirty} onClick={() => save('save')}>{t('save')}</Button></>
                  : <><Button icon={<EditOutlined />} disabled={busy} onClick={() => setEditing(true)}>{t('edit')}</Button>
                    <Tooltip title={t('snmp_profiles.delete')}><Button danger aria-label={t('snmp_profiles.delete')} icon={<DeleteOutlined />} disabled={busy} onClick={remove} /></Tooltip></>}
              </>)}
          </Space>
        </div>
          {selected.category === 'builtin' && <Alert className="profile-readonly-notice" type="info" showIcon icon={<LockOutlined />}
            message={t('snmp_profiles.builtin_notice')} />}
          {error && <Alert className="profile-error" type="error" showIcon
            message={t('snmp_profiles.operation_failed')} description={<>{error}{editing && <p>{t('snmp_profiles.edits_retained')}</p>}</>}
            action={editing && canWrite && <Button disabled={busy} onClick={() => save('validate')}>{t('snmp_profiles.revalidate')}</Button>} />}
          <div className="profile-code"><DCAEditor value={code} setValue={(value) => { setCode(value); setValidated(false); setError('') }}
            ariaLabel={`${selected.fileName} YAML`}
            editorDidMount={(instance) => { editor.current = instance }}
            onSave={() => { if (editing && dirty && !busy && selected.category === 'custom') save('save') }}
            editorOptions={{ mode: 'yaml', readOnly: !canWrite || !editing || busy, lineNumbers: true,
              phrases: {
                'Search:': t('editor_workspace.find'), 'Replace:': t('editor_workspace.replace_action'),
                'Replace all:': t('editor_workspace.replace_all'), 'With:': t('editor_workspace.replace'),
                'Replace?': t('editor_workspace.replace_confirm'), 'Yes': t('yes'), 'No': t('no'),
                'All': t('all'), 'Stop': t('cancel'),
                '(Use /re/ syntax for regexp search)': t('editor_workspace.regexp_hint'),
              } }} /></div>
          <footer className="profile-footer"><span className={validated ? 'profile-valid' : ''}>
            {validated && <CheckCircleFilled />} {validated ? t('snmp_profiles.validated') : t('snmp_profiles.validation_hint')}</span>
            <span>YAML · UTF-8</span></footer></>
          : <div className="profiles-empty">{error && <Alert type="error" showIcon message={t('snmp_profiles.operation_failed')} description={error} />}
            {busy ? <Spin /> : <Empty description={t('snmp_profiles.empty')} />}</div>}
      </main>
    </div>
    <Modal title={t('snmp_profiles.new')} className="profile-create-modal" open={!!create} onOk={createDraft} onCancel={() => setCreate(undefined)}
      okText={t('snmp_profiles.create')} cancelText={t('cancel')}>
      <label htmlFor="snmp-profile-name">{t('snmp_profiles.filename')}</label>
      <Input id="snmp-profile-name" autoFocus value={create?.fileName || ''} placeholder="vendor-router.yaml" maxLength={128}
        onChange={(event) => create && setCreate({ ...create, fileName: event.target.value })} onPressEnter={createDraft} />
      <p className="profile-create-hint">{t('snmp_profiles.filename_hint')}</p>
      <p className="profile-create-hint">{t('snmp_profiles.directory_hint')}</p>
      {profiles.some((p) => p.category === 'builtin' && p.fileName === create?.fileName) &&
        <Alert type="warning" showIcon message={t('snmp_profiles.override_hint')} />}
    </Modal>
  </div>
}
