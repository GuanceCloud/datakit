import { Button, Popover } from 'antd'
import { useTranslation } from 'react-i18next'
import styles from './RunInfo.module.scss'

export default function ElectionStatus({ value }: { value?: string | boolean }) {
  const { t } = useTranslation()
  const raw = value === undefined || value === null ? '' : String(value)
  // The stats API reports namespace::status|holder(optional update time).
  // Preserve the original value when a future or legacy format is unknown.
  const match = /^([^|]+)::([^|]+)\|(.*)$/.exec(raw)
  const namespace = match?.[1]
  const status = match?.[2] || (raw === 'true' ? 'success' : raw === 'false' ? 'defeat' : raw)
  const statuses = ['disabled', 'success', 'defeat', 'banned', 'impeached', 'not-ready']
  const knownStatus = statuses.includes(status) ? status : 'unknown'
  const label = t('run_info.election_status.' + knownStatus)
  const holder = match?.[3] || ''
  const updated = /^(.*)\(([^()]*)\)$/.exec(holder)
  const tone = knownStatus === 'success' ? styles.electionSuccess :
    ['banned', 'impeached'].includes(knownStatus) ? styles.electionWarning : styles.electionNeutral
  const detail = <div className={styles.electionDetails}>
    <dl>
      <dt>{t('status_text')}</dt><dd>{label}</dd>
      <dt>{t('run_info.election_namespace')}</dt><dd>{namespace || '—'}</dd>
      <dt>{t('run_info.election_holder')}</dt><dd>{updated?.[1] || holder || '—'}</dd>
      {updated && <><dt>{t('run_info.election_updated')}</dt><dd>{updated[2]}</dd></>}
    </dl>
    <div className={styles.electionRawLabel}>{t('run_info.election_raw')}</div>
    <pre>{raw || '—'}</pre>
  </div>
  return <div className={styles.metricItem}>
    <div className={`${styles.metricLabel} ${styles.electionHeader}`}>
      <span>{t('run_info.election')}</span>
      <Popover trigger="click" placement="bottomRight" title={t('run_info.election_details')} content={detail}>
        <Button type="link" size="small" className={styles.electionDetailButton} aria-label={t('run_info.election_details')}>{t('run_info.details')}</Button>
      </Popover>
    </div>
    <div className={`${styles.electionValue} ${tone}`}><span aria-hidden="true" />{label}</div>
    {namespace && <div className={styles.electionNamespace} title={namespace}>{namespace}</div>}
  </div>
}
