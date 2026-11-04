import { useCallback, useEffect, useRef, useState } from 'react'
import { Alert, Button, Checkbox, Modal, Space, Table, Tag } from 'antd'
import { useTranslation } from 'react-i18next'
import datakitApi, { AgentType } from 'src/store/datakitApi'
import { useAppDispatch } from 'src/hooks'
import { IDatakit, ILatestDatakitVersions } from 'src/store/type'
import { compareDatakitAIXVersions, compareDatakitVersions, getLatestDatakitVersion, isContainerMode, isDatakitManagement, isDatakitSessionLost } from 'src/helper/helper'
import { useCanManageDatakit } from 'src/hooks/useIsAdmin'

type Result = { host: IDatakit, state: 'ready' | 'skipped' | 'submitting' | 'pending' | 'verified' | 'failed' | 'unconfirmed', reason?: string, submittedAt?: number, targetVersion?: string, verifiedHost?: IDatakit }
export function BulkHostOperation({ hosts, operation, versions, onClose, onVerified, agentType = "datakit", aixVersion }: {
  agentType?: AgentType, aixVersion?: string, hosts: IDatakit[], operation: 'restart' | 'upgrade', versions: ILatestDatakitVersions, onClose: () => void, onVerified?: (host: IDatakit) => void
}) {
  const { t } = useTranslation()
  const isAdmin = useCanManageDatakit()
  const dispatch = useAppDispatch()
  const getByID = useCallback(async (params: { ids?: string, conn_ids?: string }) => {
    // Lazy query triggers share a subscription. Each concurrent target needs its
    // own subscription until its response has been consumed.
    const request = dispatch(datakitApi.endpoints.getDatakitListByID.initiate({ ...params, ...(agentType === "datakitaix" ? { agentType } : {}) }, { forceRefetch: true }))
    try { return await request.unwrap() } finally { request.unsubscribe() }
  }, [dispatch, agentType])
  const [rows, setRows] = useState<Result[]>([])
  const [loading, setLoading] = useState(true)
  const [running, setRunning] = useState(false)
  const [ack, setAck] = useState(false)
  const [executed, setExecuted] = useState(false)
  const [targetsSnapshot] = useState(() => [...hosts])
  const submitted = useRef(false)
  const currentRows = useRef(rows)
  const alive = useRef(true)
  currentRows.current = rows
  useEffect(() => { alive.current = true; return () => { alive.current = false } }, [])
  const targetFor = useCallback((host: IDatakit) => agentType === 'datakitaix' ? aixVersion : getLatestDatakitVersion(host.version, versions), [agentType, aixVersion, versions])
  const disabledReason = useCallback((host?: IDatakit, targetVersion?: string) => {
    if (!isAdmin) return t('api.permission.denied')
    if (!host || (host.os === "aix") !== (agentType === "datakitaix") || isDatakitSessionLost(host) || !isDatakitManagement(host)) return t('datakit.operation_disabled.not_running')
    if (isContainerMode(host)) return t('datakit.operation_disabled.container_' + (operation === 'restart' ? 'reload' : 'upgrade'))
    if (operation === 'upgrade') {
      const target = targetVersion || targetFor(host)
      const comparison = target ? (agentType === "datakitaix" ? compareDatakitAIXVersions : compareDatakitVersions)(host.version, target) : undefined
      if (comparison === undefined) return t('datakit.operation_disabled.version_unavailable')
      if (comparison >= 0) return t('datakit.operation_disabled.latest_version')
    }
    return ''
  }, [isAdmin, operation, t, targetFor, agentType])
  const resolveHosts = useCallback(async (targets: IDatakit[]) => {
    const latest = new Map<string, IDatakit>()
    for (let i = 0; i < targets.length; i += 100) {
      const chunk = targets.slice(i, i + 100)
      const hasStableIdentities = chunk.every(host => !!host.conn_id)
      const response = await getByID(hasStableIdentities ? { conn_ids: chunk.map(host => host.conn_id).join(',') } : { ids: chunk.map(host => host.id).join(',') })
      if (!response.success) throw new Error(response.message || t('network_error'))
      const byID = new Map(response.content.map(host => [host.id, host]))
      const byConnection = new Map(response.content.filter(host => host.conn_id).map(host => [host.conn_id, host]))
      chunk.forEach(target => {
        const host = target.conn_id ? byConnection.get(target.conn_id) : byID.get(target.id)
        if (host) latest.set(target.id, host)
      })
    }
    return latest
  }, [getByID, t])
  useEffect(() => {
    if (submitted.current) return
    let active = true
    setLoading(true)
    resolveHosts(targetsSnapshot).then(latest => {
      if (!active || !alive.current || submitted.current) return
      setRows(targetsSnapshot.map(original => {
        const host = latest.get(original.id)
        const reason = disabledReason(host)
        return { host: host || original, state: reason ? 'skipped' : 'ready', reason, targetVersion: host && operation === 'upgrade' ? targetFor(host) : undefined }
      }))
    }).catch(error => { if (active && alive.current && !submitted.current) setRows(targetsSnapshot.map(host => ({ host, state: 'failed', reason: String(error) }))) })
      .finally(() => { if (active && alive.current && !submitted.current) setLoading(false) })
    return () => { active = false }
  }, [targetsSnapshot, resolveHosts, disabledReason, operation, targetFor])
  const changeRow = (id: string, update: Partial<Result>) => { if (alive.current) setRows(prev => prev.map(row => row.host.id === id ? { ...row, ...update } : row)) }
  const execute = async (retry = false) => {
    if (!ack || !isAdmin || running || loading) return
    submitted.current = true
    setRunning(true); setExecuted(true)
    const targets = currentRows.current.filter(row => retry ? row.state === 'failed' : row.state === 'ready')
    // Each request uses a concrete host ID and the normal server authorization.
    // One failed target must not stop the remaining targets.
    let cursor = 0
    await Promise.all(Array.from({ length: Math.min(5, targets.length) }, async () => {
      while (cursor < targets.length && alive.current) {
        const target = targets[cursor++]
        changeRow(target.host.id, { state: 'submitting', reason: undefined })
        try {
          const latest = await resolveHosts([target.host])
          const host = latest.get(target.host.id)
          const targetVersion = target.targetVersion || (host && operation === 'upgrade' ? targetFor(host) : undefined)
          const reason = disabledReason(host, targetVersion)
          if (reason || !host) { changeRow(target.host.id, { state: 'skipped', reason }); continue }
          const submittedAt = Date.now()
          changeRow(target.host.id, { targetVersion, submittedAt })
          const request = operation === 'restart'
            ? dispatch(datakitApi.endpoints.reloadDatakit.initiate(host, { forceRefetch: true }))
            : dispatch(datakitApi.endpoints.upgradeDatakit.initiate({ ...host, targetVersion: targetVersion! }, { forceRefetch: true }))
          let response
          try { response = await request.unwrap() } finally { request.unsubscribe() }
          if (!response.success) throw new Error(response.message || response.errorCode || t('network_error'))
          changeRow(target.host.id, { host, state: 'pending', submittedAt, targetVersion })
        } catch (error) { changeRow(target.host.id, { state: 'failed', reason: String(error) }) }
      }
    }))
    if (alive.current) setRunning(false)
  }
  useEffect(() => {
    let active = true
    let polling = false
    const timer = setInterval(async () => {
      const pending = currentRows.current.filter(row => row.state === 'pending')
      if (polling || !pending.length) return
      polling = true
      try {
        const latest = await resolveHosts(pending.map(row => row.host))
        if (!active) return
        pending.forEach(row => {
          const host = latest.get(row.host.id)
          // AIX resolves its own latest release; the catalogue is only a reference.
          const upgraded = operation === 'upgrade' && host && (agentType === 'datakitaix'
            ? (compareDatakitAIXVersions(host.version, row.host.version) ?? 0) > 0
            : host.version === row.targetVersion && host.version !== row.host.version)
          const verified = host && isDatakitManagement(host) && !isDatakitSessionLost(host) &&
            (operation === 'upgrade' ? upgraded :
              !!host.start_time && host.start_time !== row.host.start_time)
          if (verified) { changeRow(row.host.id, { state: 'verified', verifiedHost: host }); onVerified?.(host) }
          else if (Date.now() - (row.submittedAt || Date.now()) > 120000) changeRow(row.host.id, { state: 'unconfirmed', reason: t('host_explorer.verify_timeout') })
        })
      } catch {
        if (!active) return
        pending.forEach(row => {
          if (Date.now() - (row.submittedAt || Date.now()) > 120000) changeRow(row.host.id, { state: 'unconfirmed', reason: t('host_explorer.verify_timeout') })
        })
      } finally { polling = false }
    }, 5000)
    return () => { active = false; clearInterval(timer) }
  }, [resolveHosts, operation, onVerified, t, agentType])
  const ready = rows.filter(row => row.state === 'ready').length
  const failed = rows.filter(row => row.state === 'failed').length
  const verified = rows.filter(row => row.state === 'verified').length
  const unconfirmed = rows.filter(row => row.state === 'unconfirmed').length
  const skipped = rows.filter(row => row.state === 'skipped').length
  const pending = rows.filter(row => ['ready', 'submitting', 'pending'].includes(row.state)).length
  const active = rows.some(row => ['pending', 'submitting'].includes(row.state))
  return <Modal width={900} open closable={!running} maskClosable={!running} keyboard={!running} title={t('host_explorer.bulk_' + operation)} onCancel={onClose} footer={<Space>
    <Button disabled={running} title={t('host_explorer.close_operation')} onClick={onClose}>{t('close')}</Button>
    {executed && failed > 0 && <Button disabled={running || active || !ack || !isAdmin} onClick={() => execute(true)}>{t('host_explorer.retry_failed', { count: failed })}</Button>}
    {!executed && <Button type="primary" loading={running} disabled={loading || !ready || !ack || !isAdmin} onClick={() => execute()}>{t('host_explorer.execute', { count: ready })}</Button>}
  </Space>}>
    <Alert type={failed || unconfirmed ? 'warning' : executed && !pending && verified > 0 ? 'success' : 'info'} showIcon message={executed
      ? t('host_explorer.bulk_progress', { count: targetsSnapshot.length, verified, pending, failed, unconfirmed, skipped })
      : t('host_explorer.bulk_scope', { count: targetsSnapshot.length, ready, skipped })} description={<>{t('host_explorer.bulk_verification')}{agentType === 'datakitaix' && operation === 'upgrade' && <p>{t('aix.upgrade_hint')}</p>}</>} />
    <Table size="small" rowKey={row => row.host.id} loading={loading} dataSource={rows} pagination={{ pageSize: 8 }} columns={[
      { title: t('host_name'), render: (_, row) => row.host.host_name },
      { title: 'IP', render: (_, row) => row.host.ip },
      ...(operation === 'upgrade' ? [
        { title: t('datakit_version'), render: (_, row: Result) => row.verifiedHost?.version || row.host.version || '—' },
        { title: t(agentType === 'datakitaix' ? 'aix.reference_version' : 'host_explorer.target_version'), render: (_, row: Result) => row.targetVersion || '—' }
      ] : []),
      { title: t('status_text'), render: (_, row) => <Tag color={row.state === 'verified' ? 'success' : ['failed', 'unconfirmed'].includes(row.state) ? 'warning' : undefined}>{t('host_explorer.results.' + row.state)}</Tag> },
      { title: t('host_explorer.reason'), render: (_, row) => row.reason || '—' }
    ]} />
    <Checkbox checked={ack} onChange={event => setAck(event.target.checked)}>{t('host_explorer.acknowledge')}</Checkbox>
  </Modal>
}
