import { useContext, useEffect, useRef, useState } from 'react'
import { useNavigate, useParams } from 'react-router-dom'
import { Alert, App, Button, Spin } from 'antd'
import { useTranslation } from 'react-i18next'
import { DashboardContext } from 'src/pages/Dashboard/Dashboard'
import { useLazyGetDatakitListByIDQuery, useLazyReloadDatakitQuery } from 'src/store/datakitApi'
import { isDatakitManagement } from 'src/helper/helper'
import { IDatakit } from 'src/store/type'
import AIXConfig from './AIXConfig'

export default function AIXManagement() {
  const { datakitId } = useParams()
  const { currentWorkspace } = useContext(DashboardContext)
  const { t } = useTranslation()
  const { modal, message } = App.useApp()
  const navigate = useNavigate()
  const [queryDatakit] = useLazyGetDatakitListByIDQuery()
  const [reloadDatakit, { isFetching: restarting }] = useLazyReloadDatakitQuery()
  const [datakit, setDatakit] = useState<IDatakit>()
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState('')
  const mounted = useRef(false)
  const generation = useRef(0)
  const back = () => navigate('/dashboard/aix')

  useEffect(() => {
    let active = true
    generation.current++
    mounted.current = true
    setDatakit(undefined)
    setError('')
    setLoading(true)
    if (datakitId && currentWorkspace?.uuid) {
      queryDatakit({ ids: datakitId, agentType: 'datakitaix', workspaceUUID: currentWorkspace.uuid }).unwrap()
        .then(res => {
          if (!active) return
          const row = res.success ? res.content?.find(dk => dk.id === datakitId && dk.os === 'aix'
            && dk.workspace_uuid === currentWorkspace.uuid) : undefined
          if (row && isDatakitManagement(row)) setDatakit(row)
          else setError(res.message || t('datakit.operation_disabled.not_running'))
        })
        .catch(() => { if (active) setError(t('api.data.fetch.failed')) })
        .finally(() => { if (active) setLoading(false) })
    }
    return () => { active = false; mounted.current = false }
    // Changing the display language must not discard an edited configuration.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [datakitId, currentWorkspace?.uuid, queryDatakit])

  // Registration can replace the database row while this editor stays open.
  // Resolve by connection identity without remounting or replacing unsaved edits.
  const resolveDatakit = async (): Promise<IDatakit> => {
    const currentGeneration = generation.current
    if (!datakit?.conn_id) throw new Error(t('datakit.operation_disabled.not_running'))
    const res = await queryDatakit({ conn_ids: datakit.conn_id, agentType: 'datakitaix', workspaceUUID: currentWorkspace?.uuid }).unwrap()
    if (!mounted.current || generation.current !== currentGeneration) throw new Error(t('api.data.fetch.failed'))
    const row = res.success ? res.content?.find(dk => dk.conn_id === datakit.conn_id
      && dk.os === 'aix' && dk.workspace_uuid === currentWorkspace?.uuid) : undefined
    if (!row || !isDatakitManagement(row)) throw new Error(t('datakit.operation_disabled.not_running'))
    return row
  }

  const restart = () => {
    if (!datakit) return
    const currentGeneration = generation.current
    modal.confirm({
      title: t('reload'), content: t('confirm_reload_datakit'),
      onOk: async () => {
        if (!mounted.current || generation.current !== currentGeneration) return
        try {
          const current = await resolveDatakit()
          const res = await reloadDatakit(current).unwrap()
          if (!mounted.current || generation.current !== currentGeneration) return
          if (!res.success) {
            message.error(res.message || t('api.data.fetch.failed'))
            return
          }
          message.success(t('aix.operation_accepted'))
          navigate('/dashboard/aix')
        } catch {
          if (mounted.current && generation.current === currentGeneration) message.error(t('api.data.fetch.failed'))
        }
      },
    })
  }

  if (!datakit || datakit.id !== datakitId || datakit.workspace_uuid !== currentWorkspace?.uuid) return <div style={{ padding: 12 }}>
    <Button type="link" onClick={back}>{t('aix.back')}</Button>
    {loading ? <Spin /> : <Alert type="error" message={error} />}
  </div>

  return <AIXConfig key={`${currentWorkspace?.uuid}/${datakit.id}`} datakit={datakit}
    resolveDatakit={resolveDatakit} onClose={back} onRestart={restart} restarting={restarting} />
}
