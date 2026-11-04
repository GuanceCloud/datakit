import { useContext, useEffect, useRef, useState } from 'react'
import { Alert, App, Button, Spin, Space, Tabs } from 'antd'
import { useBlocker } from 'react-router-dom'
import { ArrowLeftOutlined, EditOutlined, ReloadOutlined } from '@ant-design/icons'
import { isDatakitManagement } from 'src/helper/helper'
import layout from './AIXConfig.module.scss'
import styles from '../DkInfo/DkInfo.module.scss'
import '../DatakitInfoNav/DatakitInfoNav.scss'
import { useTranslation } from 'react-i18next'
import { getDatakitConfig, saveDatakitConfig } from 'src/api/api'
import { IDatakit } from 'src/store/type'
import { useCanManageDatakit } from 'src/hooks/useIsAdmin'
import { DashboardContext } from 'src/pages/Dashboard/Dashboard'
import DCAEditor from '../DCAEditor/DCAEditor'

interface Props {
  datakit: IDatakit
  resolveDatakit: () => Promise<IDatakit>
  onClose: () => void
  onRestart: () => void
  restarting?: boolean
}

// Mounted per host/workspace; configuration and edits never enter the shared list store.
export default function AIXConfig({ datakit, resolveDatakit, onClose, onRestart, restarting = false }: Props) {
  const { t } = useTranslation()
  const { modal } = App.useApp()
  const canManage = useCanManageDatakit()
  const { setHostDirty } = useContext(DashboardContext)
  const mounted = useRef(false)
  const [loading, setLoading] = useState(true)
  const [loaded, setLoaded] = useState(false)
  const [saving, setSaving] = useState(false)
  const [editing, setEditing] = useState(false)
  const [source, setSource] = useState('')
  const [value, setValue] = useState('')
  const [error, setError] = useState('')
  const [backup, setBackup] = useState('')
  const [configPath, setConfigPath] = useState('')

  useEffect(() => {
    let active = true
    mounted.current = true
    getDatakitConfig(datakit, '').then(([err, content]) => {
      if (!active) return
      const configText = typeof content === 'string' ? content : content?.config
      if (err || typeof configText !== 'string') {
        setError(err || t('api.data.fetch.failed'))
      } else {
        setSource(configText)
        setValue(configText)
        setConfigPath(typeof content?.path === 'string' ? content.path : '')
        setLoaded(true)
      }
    }).catch(() => { if (active) setError(t('api.data.fetch.failed')) })
      .finally(() => { if (active) setLoading(false) })
    return () => { active = false; mounted.current = false }
    // The parent remounts this page when the host/workspace changes.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])

  const dirty = value !== source || saving
  useEffect(() => {
    setHostDirty?.(dirty)
    const beforeUnload = (event: BeforeUnloadEvent) => { event.preventDefault(); event.returnValue = '' }
    if (dirty) window.addEventListener('beforeunload', beforeUnload)
    return () => { setHostDirty?.(false); window.removeEventListener('beforeunload', beforeUnload) }
  }, [dirty, setHostDirty])

  const blocker = useBlocker(({ currentLocation, nextLocation }) =>
    currentLocation.pathname !== nextLocation.pathname && (value !== source || saving))
  useEffect(() => {
    if (blocker.state !== 'blocked') return
    if (saving) {
      blocker.reset()
      return
    }
    const confirmation = modal.confirm({
      title: t('aix.discard_changes'),
      onOk: () => blocker.proceed(),
      onCancel: () => blocker.reset(),
    })
    return () => confirmation.destroy()
  }, [blocker, saving, modal, t])

  const save = async () => {
    if (!canManage || !editing || saving || !loaded || value === source) return
    setSaving(true)
    setError('')
    try {
      const current = await resolveDatakit()
      if (!mounted.current) return
      const [err, result] = await saveDatakitConfig(current, {
        path: '', config: value, isNew: false, inputName: '', isForce: false,
      })
      if (!mounted.current) return
      if (err) {
        setError(err)
        return
      }
      setSource(value)
      setEditing(false)
      setBackup(result?.backup || 'datakitaix.toml.bak')
      if (typeof result?.path === 'string') setConfigPath(result.path)
    } catch {
      if (mounted.current) setError(t('api.data.fetch.failed'))
    } finally {
      if (mounted.current) setSaving(false)
    }
  }

  return <div className={styles.dkinfo}>
    <div className={styles.hostSelector}>
      <Button type="link" icon={<ArrowLeftOutlined />} onClick={onClose} disabled={saving}>{t('aix.back')}</Button>
      <span className={styles.hostLabel}>{t('shell.host')}</span>
      <span className={layout.hostName}>{datakit.host_name}</span>
      <span className={`${styles.hostState} ${isDatakitManagement(datakit) ? '' : styles.hostOffline}`}>
        {t(isDatakitManagement(datakit) ? 'shell.running' : 'datakit.stopped')}
      </span>
      <span className={layout.hostDetails}>{datakit.ip} · {datakit.os}/{datakit.arch}</span>
    </div>
    <div className={styles.nav}>
      <div className={`${styles.tabs} nav-container`}>
        <Tabs activeKey="config" tabBarStyle={{ marginBottom: 0 }}
          items={[{ key: 'config', label: t('label.collector_config') }]} />
      </div>
      <Space className={styles.buttons}>
        <Button size="small" icon={<ReloadOutlined />} disabled={!canManage || !loaded || editing || saving}
          loading={restarting} onClick={onRestart}>{t('reload')}</Button>
      </Space>
    </div>
    <div className={`${styles.content} ${layout.content}`}>
      <Alert type="info" showIcon message={t('aix.config_hint')} />
      {error && <Alert type="error" showIcon message={error} />}
      {backup && <Alert type="success" showIcon message={t('aix.config_saved', { backup, interpolation: { escapeValue: false } })} />}
      <section className={layout.configCard} aria-label={t('label.collector_config')}>
        <div className={layout.configToolbar}>
          <div className={layout.path}>
            <span>{t('file_path')}: </span>
            {configPath ? <code>{configPath}</code> : <span>{loaded ? t('aix.path_unavailable') : '—'}</span>}
          </div>
          <Space>
            {editing ? <>
              <Button size="small" disabled={saving} onClick={() => { setValue(source); setEditing(false); setError('') }}>{t('cancel')}</Button>
              <Button size="small" type="primary" loading={saving} disabled={!canManage || value === source} onClick={save}>{t('save')}</Button>
            </> : <Button size="small" type="primary" icon={<EditOutlined />}
              disabled={!canManage || !loaded || restarting} onClick={() => setEditing(true)}>{t('edit')}</Button>}
          </Space>
        </div>
        <Spin spinning={loading}>
          {loaded && <DCAEditor value={value} setValue={setValue} onSave={save}
            editorOptions={{ readOnly: !canManage || !editing || saving }}
            editorDidMount={editor => editor.setSize('100%', '60vh')} />}
        </Spin>
      </section>
    </div>
  </div>
}
