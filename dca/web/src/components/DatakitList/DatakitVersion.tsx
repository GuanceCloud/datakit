import { ArrowUpOutlined } from '@ant-design/icons'
import { Button, Tooltip } from 'antd'
import { useTranslation } from 'react-i18next'
import { getLatestDatakitVersion, isContainerMode, isDatakitManagement, isDatakitSessionLost, isNewerDatakitVersionAvailable } from 'src/helper/helper'
import { IDatakit, ILatestDatakitVersions } from 'src/store/type'

export function DatakitVersion({ host, versions, canManage, onUpgrade }: {
  host: IDatakit, versions: ILatestDatakitVersions, canManage: boolean, onUpgrade: () => void
}) {
  const { t } = useTranslation()
  const version = host.version || ''
  const versionText = <span className="host-version-text" title={version || undefined}>{version || '—'}</span>
  if (!isNewerDatakitVersionAvailable(version, versions)) return versionText

  const target = getLatestDatakitVersion(version, versions)
  const disabledReason = !canManage ? t('api.permission.denied')
    : isDatakitSessionLost(host) ? t('datakit.operation_disabled.no_session')
    : !isDatakitManagement(host) ? t('datakit.operation_disabled.not_running')
    : isContainerMode(host) ? t('datakit.operation_disabled.container_upgrade') : ''
  const upgradeLabel = `${t('upgrade_datakit')}: ${version} → ${target}`

  return <span className="host-version-cell">
    {versionText}
    <Tooltip title={<>{upgradeLabel}{disabledReason && <><br />{disabledReason}</>}</>}>
      <span className="host-version-upgrade"><Button size="small" type="text" icon={<ArrowUpOutlined />} disabled={!!disabledReason}
        style={disabledReason ? undefined : { color: '#19be6b' }}
        aria-label={`${t('upgrade')} ${host.host_name} → ${target}`} onClick={onUpgrade} /></span>
    </Tooltip>
  </span>
}
