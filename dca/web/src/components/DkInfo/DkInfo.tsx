import { createContext, ReactNode, SetStateAction, useCallback, useContext, useEffect, useMemo, useState } from 'react';
import { Outlet, useLocation, useNavigate } from 'react-router-dom';
import { App, Avatar, Button, Select, SelectProps, Space, Spin, Tooltip } from 'antd'
import { ArrowLeftOutlined, LoadingOutlined, ReloadOutlined, SyncOutlined } from '@ant-design/icons';
import { connect } from 'react-redux';

import styles from './DkInfo.module.scss'
import './Tabs.scss'
import NetworkErrorImg from '../../assets/network-error.png'
import { RootState } from 'src/store';
import { DatakitTab, setDatakitTab } from 'src/store/history/history';
import { IDatakit, IDatakitStat } from 'src/store/type';
import { useLazyGetDatakitListQuery, useLazyGetDatakitStatQuery } from 'src/store/datakitApi';
import { BulkHostOperation } from '../DatakitList/BulkHostOperation';
import { DatakitInfoNav } from '../DatakitInfoNav/DatakitInfoNav';
import { useAppSelector } from 'src/hooks';
import { useCanManageDatakit } from 'src/hooks/useIsAdmin';
import { getLatestDatakitVersion, isContainerMode, isDatakitManagement, isDatakitSessionLost, isNewerDatakitVersionAvailable } from 'src/helper/helper';
import { DashboardContext, getOSIcon } from 'src/pages/Dashboard/Dashboard';
import { useTranslation } from 'react-i18next';

type DkInfoContextType = {
  datakit?: IDatakit
  datakitStat?: IDatakitStat
  setHasUnsavedChanges?: (dirty: boolean) => void
}

const defaultDkInfoContextValue: DkInfoContextType = {
  datakit: undefined,
  datakitStat: undefined,
}

export const DkInfoContext = createContext<DkInfoContextType>(defaultDkInfoContextValue)

export type DatakitProps = {
  datakit: IDatakit
  datakitStat: IDatakitStat | null
  loading: boolean
  error: boolean
  isAdmin?: boolean
  reload: () => void
  refresh: (showLoading?: boolean) => void
  goHelp?: (inputName?: string) => void
}

export function Nodata({ loading, isError = false, refresh }) {
  const { t } = useTranslation()
  return <div style={{ textAlign: "center", paddingTop: "50px", flex: 1 }}>
    {loading ?
      <Spin indicator={<LoadingOutlined style={{ fontSize: 40, color: "var(--dca-brand-color, #FF6600)" }} spin />} />
      :
      isError ?
        <div>
          <div>
            <img src={NetworkErrorImg} alt="" />
          </div>
          <div>
            <span>{t("network_error")}</span>
            <span onClick={refresh} style={{ paddingLeft: '5px', color: '#537CD5', cursor: 'pointer' }}>{t("refresh")}</span>
          </div>
        </div>
        : t("no_data")
    }
  </div>
}

function DkInfo() {
  const { t } = useTranslation()
  const { modal } = App.useApp()
  const canManage = useCanManageDatakit()
  const location = useLocation()
  const navigate = useNavigate()
  const { state } = location
  const routesWithoutDatakitStat = ['/log']
  const requiresDatakitStat = !routesWithoutDatakitStat.some((suffix) => location.pathname.endsWith(suffix))
  const { currentWorkspace, latestDatakitVersions, setManagedDatakit, setHostDirty } = useContext(DashboardContext)
  const isCurrentDatakit = useCallback((dk?: IDatakit) => !!dk && dk.os !== 'aix'
    && (!dk.workspace_uuid || dk.workspace_uuid === currentWorkspace?.uuid), [currentWorkspace?.uuid])
  const [selectedDatakit, setDatakit] = useState<IDatakit>(state?.datakit)
  const datakit = isCurrentDatakit(selectedDatakit) ? selectedDatakit : undefined
  const [datakitStat, setDatakitStat] = useState<IDatakitStat>()
  const [hasUnsavedChanges, setHasUnsavedChanges] = useState(false)
  const [operation, setOperation] = useState<{ type: 'restart' | 'upgrade', hosts: IDatakit[] }>()
  const [datakitsOptions, setDatakitsOptions] = useState<SelectProps["options"]>([])

  const storedDatakits = useAppSelector((state) => state.datakit.value)
  const datakits = useMemo(() => (storedDatakits || []).filter(isCurrentDatakit), [storedDatakits, isCurrentDatakit])

  useEffect(() => {
    if (datakit) setManagedDatakit?.(datakit)
  }, [datakit, setManagedDatakit])

  const [searchHosts] = useLazyGetDatakitListQuery()
  const [hostSearch, setHostSearch] = useState('')
  const [hostSearching, setHostSearching] = useState(false)

  useEffect(() => {
    setHostDirty?.(hasUnsavedChanges)
    return () => setHostDirty?.(false)
  }, [hasUnsavedChanges, setHostDirty])

  useEffect(() => {
    if (!hasUnsavedChanges) return
    const beforeUnload = (event: BeforeUnloadEvent) => {
      event.preventDefault()
      event.returnValue = ''
    }
    window.addEventListener('beforeunload', beforeUnload)
    return () => window.removeEventListener('beforeunload', beforeUnload)
  }, [hasUnsavedChanges])

  useEffect(() => {
    let active = true
    let request: ReturnType<typeof searchHosts> | undefined
    const timer = setTimeout(() => {
      setHostSearching(true)
      request = searchHosts({ pageIndex: 1, pageSize: 50, search: hostSearch, workspaceUUID: currentWorkspace?.uuid })
      request.unwrap().then(response => {
        if (active && response.success) setDatakitsOptions([...(datakit ? [datakit] : []), ...response.content.data.filter(v => isCurrentDatakit(v) && v.id !== datakit?.id)].map(v => ({ label: v.host_name + ' · ' + v.ip, value: v.id, datakit: v, disabled: !isDatakitManagement(v) })))
      }).catch(() => {}).finally(() => { if (active) setHostSearching(false) })
    }, 250)
    return () => { active = false; clearTimeout(timer); request?.abort() }
  }, [hostSearch, searchHosts, datakit, currentWorkspace?.uuid, isCurrentDatakit])

  const [getDatakitStat, {
    currentData: datakitStatResponse,
    isFetching: isFetchingDatakitStat,
    isError: isErrorDatakitStat }] = useLazyGetDatakitStatQuery()

  const fetchDatakitStat = useCallback(() => {
    if (!datakit) {
      return
    }

    getDatakitStat(datakit)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [datakit])

  useEffect(() => {
    if (isErrorDatakitStat) {
      return
    }

    if (!datakitStatResponse) {
      return
    }
    let { content } = datakitStatResponse
    content && setDatakitStat(content)
  }, [datakitStatResponse, isErrorDatakitStat])

  useEffect(() => {
    fetchDatakitStat()
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [datakit])

  useEffect(() => {
    if (datakits) {
      let options: SetStateAction<SelectProps["options"]> = datakits.map((v: IDatakit) => {
        return {
          label: <Space size={1}><Avatar size={16} src={getOSIcon(v.os)} />{v.host_name}</Space>,
          value: v.id,
          datakit: v,
          // a running row without a live session cannot be managed either
          disabled: !isDatakitManagement(v)
        }
      })

      setDatakitsOptions(options)
    }
  }, [datakits])

  const startOperation = (type: 'restart' | 'upgrade') => {
    if (!datakit) return
    const open = () => setOperation({ type, hosts: [datakit] })
    if (hasUnsavedChanges) modal.confirm({ title: t('confirm'), content: t('host_explorer.operation_dirty_hint'),
      okText: t('confirm'), cancelText: t('cancel'), onOk: open })
    else open()
  }

  const verifiedHost = useCallback((host: IDatakit) => {
    setHasUnsavedChanges(false)
    setDatakitStat(undefined)
    setDatakit(host)
    navigate(location.pathname, { replace: true, state: { datakit: host } })
  }, [navigate, location.pathname])

  const refresh = () => {
    fetchDatakitStat()
  }

  const getReloadDisabledReason = useCallback((dk: IDatakit) => {
    if (!canManage) return t("api.permission.denied")
    if (isDatakitSessionLost(dk)) {
      return t("datakit.operation_disabled.no_session")
    }
    if (!isDatakitManagement(dk)) {
      return t("datakit.operation_disabled.not_running")
    }
    if (isContainerMode(dk)) {
      return t("datakit.operation_disabled.container_reload")
    }
    return ""
  }, [canManage, t])

  const getUpgradeDisabledReason = useCallback((dk: IDatakit) => {
    if (!canManage) return t("api.permission.denied")
    if (isDatakitSessionLost(dk)) {
      return t("datakit.operation_disabled.no_session")
    }
    if (!isDatakitManagement(dk)) {
      return t("datakit.operation_disabled.not_running")
    }
    if (isContainerMode(dk)) {
      return t("datakit.operation_disabled.container_upgrade")
    }
    if (!getLatestDatakitVersion(dk.version, latestDatakitVersions)) {
      return t("datakit.operation_disabled.version_unavailable")
    }
    if (!isNewerDatakitVersionAvailable(dk.version, latestDatakitVersions)) {
      return t("datakit.operation_disabled.latest_version")
    }
    return ""
  }, [canManage, latestDatakitVersions, t])

  const renderActionButton = (button: ReactNode, disabledReason: string) => {
    if (!disabledReason) {
      return button
    }

    return (
      <Tooltip title={disabledReason}>
        <span>{button}</span>
      </Tooltip>
    )
  }

  // change datakit
  const changeDatakit = (value, option) => {
    if (!isCurrentDatakit(option?.datakit) || option.datakit.id === datakit?.id) return
    const change = () => { setHasUnsavedChanges(false); setDatakitStat(undefined); setDatakit(option.datakit); navigate(location.pathname, { replace: true, state: { datakit: option.datakit } }) }
    if (hasUnsavedChanges) {
      modal.confirm({ title: t('confirm'), content: t('edit_state_away'),
        okText: t('confirm'), cancelText: t('cancel'), onOk: change })
    } else { change() }
  }

  const searchDatakit = (value: string) => setHostSearch(value)

  if (!datakit) {
    return <div className={styles.nodata}>
      <div className={styles.img}></div>
      <div className={styles.text}>{t("select_datakit_view")}</div>
    </div>
  }

  const isBlockingLoading = requiresDatakitStat && isFetchingDatakitStat
  const isBlockingError = requiresDatakitStat && isErrorDatakitStat
  const canRenderContent = datakit && (!requiresDatakitStat || !!datakitStat)
  const reloadDisabledReason = getReloadDisabledReason(datakit)
  const upgradeDisabledReason = getUpgradeDisabledReason(datakit)
  const hostSelector = <div className={styles.hostSelector}>
    <Button type="link" icon={<ArrowLeftOutlined />} onClick={() => navigate('/dashboard')}>{t('host_explorer.back_hosts')}</Button>
    <span className={styles.hostLabel}>{t('shell.host')}</span>
    <Select aria-label={t('select_datakit')} showSearch placeholder={t('select_datakit')}
      style={{ width: 300 }} value={datakit.id} filterOption={false} loading={hostSearching} onChange={changeDatakit}
      onSearch={searchDatakit} options={datakitsOptions} />
    <span className={`${styles.hostState} ${isDatakitManagement(datakit) ? '' : styles.hostOffline}`}>
      {t(isDatakitManagement(datakit) ? 'shell.running' : 'datakit.stopped')}
    </span>
    <span className={styles.hostLabel}>{datakit.ip} · {datakit.os}/{datakit.arch}</span>
  </div>

  return (
    <div className={styles.dkinfo}>
      {hostSelector}
      <div className={styles.nav}>
        <div className={styles["tabs"]}>
          <DatakitInfoNav datakit={datakit} />
        </div>
        <Space className={styles["buttons"]}>
          {renderActionButton(
            <Button type="default" size={'small'} disabled={!!upgradeDisabledReason} onClick={() => startOperation('upgrade')}>
              <span className="fth-iconfont-Update size-14"> </span>
              <span className={styles.text}>{t("upgrade")}</span>
            </Button>,
            upgradeDisabledReason
          )}
          {renderActionButton(
            <Button type="default" size={'small'} disabled={!!reloadDisabledReason} onClick={() => startOperation('restart')}>
              <ReloadOutlined className={styles.icon} />
              <span className={styles.text}>{t("reload")}</span>
            </Button>,
            reloadDisabledReason
          )}
          <Button type="default" size={'small'} loading={isFetchingDatakitStat} onClick={() => refresh()}>
            <SyncOutlined className={styles.icon} />
            <span className={styles.text}>{t("refresh")}</span>
          </Button>
        </Space>
      </div>
      <div className={styles.content} >
        {requiresDatakitStat && isErrorDatakitStat && datakitStat && <div role="alert">{t('network_error')}</div>}
        {
          canRenderContent ?
            <DkInfoContext.Provider key={datakit.id} value={{
              datakit,
              datakitStat,
              setHasUnsavedChanges,
            }}>
              <Outlet />
            </DkInfoContext.Provider>
            :
            <Nodata
              loading={isBlockingLoading}
              isError={isBlockingError}
              refresh={refresh} />
        }
      </div>
      {operation && <BulkHostOperation hosts={operation.hosts} operation={operation.type} versions={latestDatakitVersions}
        onVerified={verifiedHost} onClose={() => setOperation(undefined)} />}
    </div>
  )
}


export default connect((state: RootState) => {
  return { datakitTab: state.history.datakitTab }
}, {
  updateDatakitTab: (datakitTab: DatakitTab) => setDatakitTab(datakitTab),
})(DkInfo)
