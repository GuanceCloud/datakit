import { useEffect, useState } from 'react'
import { Button, Modal } from 'antd'
import { useTranslation } from 'react-i18next'
import { isSessionExpired, SESSION_EXPIRED, SESSION_RESTORED } from 'src/api/session'

export default function SessionExpired() {
  const { t } = useTranslation()
  const [open, setOpen] = useState(false)
  const [checking, setChecking] = useState(false)
  const [error, setError] = useState('')

  useEffect(() => {
    const expired = () => { setOpen(true) }
    window.addEventListener(SESSION_EXPIRED, expired)
    return () => window.removeEventListener(SESSION_EXPIRED, expired)
  }, [])

  const resume = async () => {
    setChecking(true); setError('')
    try {
      const response = await fetch('/api/console/accountPermissions', { cache: 'no-store' })
      const result = await response.json()
      if (!response.ok || result.code !== 200 || result.success === false) {
        setError(t(isSessionExpired(result, response.status) ? 'session.still_expired' : 'session.check_failed')); return
      }
      setOpen(false)
      window.dispatchEvent(new Event(SESSION_RESTORED))
    } catch { setError(t('session.check_failed')) }
    finally { setChecking(false) }
  }

  return <Modal title={t('session.title')} open={open} closable={false} maskClosable={false}
    footer={[
      <Button key="resume" loading={checking} onClick={resume}>{t('session.resume')}</Button>,
      <Button key="login" type="primary" href="/console/dca" target="_blank" rel="noopener noreferrer">{t('session.login')}</Button>,
    ]}>
    <p>{t('session.description')}</p>
    {error && <p role="alert" style={{ color: '#cf1322' }}>{error}</p>}
  </Modal>
}
