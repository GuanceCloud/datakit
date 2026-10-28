import { Button, Dropdown, Input, Modal, Select, Switch, Tag, message } from 'antd'
import { useContext, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { ClearOutlined, CopyOutlined, DownloadOutlined, PauseOutlined, PlayCircleOutlined, ReloadOutlined } from '@ant-design/icons'
import { downloadLogFile } from 'src/api/api'
import { alertError } from 'src/helper/helper'
import { useCanManageDatakit, useIsAdmin } from 'src/hooks/useIsAdmin'
import { useTranslation } from 'react-i18next'
import { DkInfoContext } from '../DkInfo'
import { filterLogs, LogLine, MAX_LINE_COUNT } from './logStream'
import useLogStream from './useLogStream'
import styles from './Log.module.scss'
import VirtualList, { ListRef } from 'rc-virtual-list'

function highlight(text: string, query: string) {
  if (!query) return text
  const parts: React.ReactNode[] = []
  let cursor = 0
  let found = text.toLowerCase().indexOf(query)
  while (found >= 0) {
    parts.push(text.slice(cursor, found), <mark key={found}>{text.slice(found, found + query.length)}</mark>)
    cursor = found + query.length
    found = text.toLowerCase().indexOf(query, cursor)
  }
  parts.push(text.slice(cursor))
  return parts
}

export default function Log() {
  const { t } = useTranslation()
  const { datakit } = useContext(DkInfoContext)
  const isAdmin = useIsAdmin()
  const canManage = useCanManageDatakit()
  const [type, setType] = useState('log')
  const [isPaused, setIsPaused] = useState(false)
  const [isFollowing, setIsFollowing] = useState(true)
  const [searchText, setSearchText] = useState('')
  const [levelFilter, setLevelFilter] = useState('ALL')
  const [wrap, setWrap] = useState(true)
  const [font, setFont] = useState(13)
  const [focus, setFocus] = useState(false)
  const [lineLimit, setLineLimit] = useState(MAX_LINE_COUNT)
  const [viewport, setViewport] = useState({ height: 360, width: 640 })
  const virtualRef = useRef<ListRef>(null)
  const programmaticScroll = useRef(false)
  const historyAnchor = useRef<{ id: number; offset: number; first: number }>()
  const [selected, setSelected] = useState<LogLine>()
  const [activeMatch, setActiveMatch] = useState(0)
  const contentRef = useRef<HTMLDivElement>(null)
  const searchRef = useRef<any>(null)
  const stream = useLogStream(datakit?.id, type, isPaused || !isFollowing, !!datakit?.status && datakit.status !== 'running', datakit?.conn_id, lineLimit)
  const query = searchText.trim().toLowerCase()
  const filtered = useMemo(() => filterLogs(stream.lines, levelFilter, query), [stream.lines, levelFilter, query])
  const matches = useMemo(() => query ? filtered.filter(line => line.text.toLowerCase().includes(query)) : [], [filtered, query])
  const source = t(type === 'log' ? 'log.description.datakit' : 'log.description.gin')
  const statusColor = stream.status === 'connected' ? 'success' : ['connecting', 'reconnecting'].includes(stream.status) ? 'processing' : 'error'
  useEffect(() => { setSelected(undefined); setIsFollowing(true); setIsPaused(false) }, [datakit?.id, type])
  useEffect(() => {
    const el = contentRef.current
    if (!el) return
    const measure = () => setViewport({ height: el.clientHeight || 360, width: el.clientWidth || 640 })
    measure()
    const observer = typeof ResizeObserver === 'undefined' ? undefined : new ResizeObserver(measure)
    observer?.observe(el)
    return () => observer?.disconnect()
  }, [])
  useLayoutEffect(() => {
    if (isFollowing && filtered.length) {
      historyAnchor.current = undefined
      programmaticScroll.current = true
      virtualRef.current?.scrollTo({ index: filtered.length - 1, align: 'bottom' })
      const timer = setTimeout(() => { programmaticScroll.current = false }, 100)
      return () => clearTimeout(timer)
    }
    const anchor = historyAnchor.current
    if (anchor && stream.lines[0]?.id !== anchor.first) {
      programmaticScroll.current = true
      virtualRef.current?.scrollTo({ key: anchor.id, align: 'top', offset: anchor.offset })
      historyAnchor.current = undefined
      const timer = setTimeout(() => { programmaticScroll.current = false }, 100)
      return () => clearTimeout(timer)
    }
  }, [filtered, isFollowing, stream.lines])
  useEffect(() => { setActiveMatch(0) }, [query, levelFilter])

  const jumpToMatch = (delta: number) => {
    if (!matches.length) return
    const index = (activeMatch + delta + matches.length) % matches.length
    setActiveMatch(index)
    virtualRef.current?.scrollTo({ key: matches[index].id, align: 'auto' })
  }
  const copy = async (text: string) => {
    try { await navigator.clipboard.writeText(text); message.success(t('log.action.copied')) }
    catch { message.error(t('log.action.copy_failed')) }
  }
  const exportFiltered = () => {
    const url = URL.createObjectURL(new Blob([filtered.map(line => line.text).join('\n') + '\n'], { type: 'text/plain;charset=utf-8' }))
    const link = document.createElement('a')
    link.href = url
    link.download = `${datakit?.host_name || 'datakit'}-${type}-filtered.log`.replace(/[/\\:*?"<>|]/g, '_')
    link.click()
    setTimeout(() => URL.revokeObjectURL(url), 1000)
  }
  const download = async () => { if (datakit) { const err = await downloadLogFile(datakit, type); if (err) alertError(err) } }
  const loadOlder = () => {
    setIsFollowing(false)
    const holder = virtualRef.current?.nativeElement.querySelector('.rc-virtual-list-holder')
    const top = holder?.getBoundingClientRect().top || 0
    const first = Array.from(holder?.querySelectorAll<HTMLElement>('[data-log-id]') || []).find(el => el.getBoundingClientRect().bottom > top)
    if (first) historyAnchor.current = { id: Number(first.dataset.logId), offset: first.getBoundingClientRect().top - top, first: stream.lines[0]?.id }
    void stream.loadOlder()
  }
  const latest = () => { setIsFollowing(true); setIsPaused(false) }
  const selectedIndex = stream.lines.findIndex(line => line.id === selected?.id)
  const context = selectedIndex >= 0 ? stream.lines.slice(Math.max(0, selectedIndex - 5), selectedIndex + 6) : selected ? [selected] : []
  const empty = query || levelFilter !== 'ALL' ? 'no_matches' : stream.status === 'connected' ? 'waiting' : stream.status

  return <section className={`${styles.container}${focus ? ' ' + styles.focus : ''}`} aria-label={t('log.title')}
    onKeyDown={event => {
      if ((event.ctrlKey || event.metaKey) && event.key.toLowerCase() === 'f') { event.preventDefault(); setIsFollowing(false); searchRef.current?.focus() }
      if (event.key === 'Escape') setFocus(false)
    }}>
    {focus && <div className={styles.context}><Button type="text" onClick={() => setFocus(false)}>← {t('log.action.exit_focus')}</Button><span>{datakit?.host_name} / {source}</span></div>}
    <header className={styles.header}>
      <div className={styles.identity}>
        <Select aria-label={t('log.source')} value={type} onChange={setType} options={[
          { value: 'log', label: t('log.description.datakit') }, { value: 'gin.log', label: t('log.description.gin') },
        ]} />
        <Tag color={statusColor}>{t(`log.connection.${stream.status}`)}</Tag>
        <span className={styles.meta}>{t('log.meta.last_received')}: {stream.lastReceived || '—'}</span>
        {['disconnected', 'reconnecting', 'unavailable'].includes(stream.status) && <Button size="small" title={t('log.action.reconnect')} onClick={stream.reconnect} icon={<ReloadOutlined />}>{t('log.action.reconnect')}</Button>}
      </div>
      <div className={styles.actions}>
        <Button size="small" onClick={() => setFocus(!focus)}>{t(focus ? 'log.action.exit_focus' : 'log.action.focus')}</Button>
        <Dropdown trigger={['click']} menu={{ items: [
          { key: 'filtered', label: t('log.action.export_filtered'), disabled: !filtered.length },
          ...(isAdmin || canManage ? [{ key: 'file', label: t('log.action.download_file') }] : []),
        ], onClick: ({ key }) => key === 'filtered' ? exportFiltered() : void download() }}>
          <Button size="small" icon={<DownloadOutlined />}>{t('export')}</Button>
        </Dropdown>
      </div>
    </header>
    <div className={styles.historyBar}>
      <Button size="small" loading={stream.historyLoading} disabled={!stream.canLoadOlder || stream.historyLoading} onClick={loadOlder}>{t('log.action.load_older')}</Button>
      <span>{t('log.meta.initial_page')}</span>
      <Select size="small" aria-label={t('log.capacity')} value={lineLimit} onChange={setLineLimit} options={[5000,10000,50000].map(value => ({ value, label: t('log.meta.capacity', { count: value, formattedCount: value.toLocaleString() }) }))} />
    </div>
    {stream.historyError && <div role="alert" className={styles.failureNotice}><span>{t(stream.historyError === 'log.cursor.stale' ? 'log.empty.file_changed' : 'log.empty.history_failed')}</span><Button size="small" onClick={() => { latest(); stream.clear(); stream.reconnect() }}>{t('log.action.reload_view')}</Button></div>}
    <div className={styles.toolbar}>
      <Input ref={searchRef} aria-label={t('log.search.placeholder')} allowClear placeholder={t('log.search.placeholder')}
        value={searchText} onChange={event => { setSearchText(event.target.value); if (event.target.value) setIsFollowing(false) }}
        onPressEnter={event => jumpToMatch(event.shiftKey ? -1 : 1)} />
      <Select aria-label={t('log.level')} value={levelFilter} onChange={setLevelFilter} options={['ALL', 'ERROR', 'WARN', 'INFO', 'DEBUG', 'TRACE', 'FATAL', 'PANIC'].map(value => ({ value, label: value === 'ALL' ? t('all') : value }))} />
      {query && <div className={styles.matches}><span>{t('log.meta.matches', { count: matches.length })}</span><Button size="small" disabled={!matches.length} aria-label={t('log.action.previous')} onClick={() => jumpToMatch(-1)}>↑</Button><Button size="small" disabled={!matches.length} aria-label={t('log.action.next')} onClick={() => jumpToMatch(1)}>↓</Button></div>}
      <div className={styles.controls}>
        <span>{t('log.meta.follow')}</span><Switch size="small" aria-label={t('log.meta.follow')} checked={isFollowing} onChange={setIsFollowing} />
        <Button size="small" title={t(isPaused ? 'log.action.resume' : 'log.action.pause')} icon={isPaused ? <PlayCircleOutlined /> : <PauseOutlined />} onClick={() => { setIsPaused(!isPaused); if (isPaused) setIsFollowing(true) }}>{t(isPaused ? 'log.action.resume' : 'log.action.pause')}</Button>
        <Button size="small" title={t('log.action.clear')} icon={<ClearOutlined />} onClick={stream.clear}>{t('log.action.clear')}</Button>
      </div>
    </div>
    {(isPaused || !isFollowing) && <div className={styles.notice}><span>{t(isPaused ? 'log.meta.paused' : 'log.meta.reading', { count: stream.pending })}</span><Button type="link" size="small" onClick={latest}>{t('log.action.latest')}</Button></div>}
    {stream.reconnected && <div className={styles.notice}>{t('log.meta.reconnected')}</div>}
    {stream.reason && <div role="alert" className={styles.failureNotice}>{t(stream.reason === 'stdout.not.supported' ? 'log.empty.stdout' : 'log.empty.unavailable')}</div>}
    <div className={`${styles.content}${wrap ? ' ' + styles.wrap : ''}`} ref={contentRef} tabIndex={0} aria-label={t('log.content')} style={{ fontSize: font }}
      onWheelCapture={() => { programmaticScroll.current = false }}
      onPointerDownCapture={() => { programmaticScroll.current = false }}
      onKeyDownCapture={() => { programmaticScroll.current = false }}
      onScrollCapture={event => {
        if (programmaticScroll.current) return
        const el = event.target as HTMLElement
        const bottom = el.scrollHeight - el.clientHeight - el.scrollTop <= 24
        if (!bottom && isFollowing) setIsFollowing(false)
        else if (bottom && !isFollowing && !query) setIsFollowing(true)
      }}>
      {!filtered.length && <div className={styles.empty}>{t(`log.empty.${empty}`)}</div>}
      {!!filtered.length && <VirtualList ref={virtualRef} data={filtered} height={viewport.height} itemHeight={Math.ceil(font * 1.65 + 4)} itemKey="id"
        scrollWidth={wrap ? undefined : Math.max(viewport.width, Math.min(100000, filtered.reduce((max, line) => Math.max(max, line.text.length), 0) * font * .65 + 110))}>
      {(line, index, { style }) => <div style={style} className={`${styles.line} ${line.level ? styles[line.level.toLowerCase()] || '' : ''} ${matches[activeMatch]?.id === line.id ? styles.match : ''}`} key={line.id} data-log-id={line.id}>
        <button className={styles.number} title={t('log.action.context')} aria-label={t('log.action.context_line', { id: index + 1 })} onClick={() => { setIsFollowing(false); setSelected(line) }}>{index + 1}</button>
        <pre>{highlight(line.text, query)}</pre>
        <button className={styles.copy} title={t('log.action.copy')} aria-label={t('log.action.copy_line', { id: index + 1 })} onClick={() => void copy(line.text)}><CopyOutlined /></button>
      </div>}
      </VirtualList>}
    </div>
    <footer className={styles.footer}>
      <span>{t('log.meta.showing', { shown: filtered.length, total: stream.lines.length })} · {t('log.meta.scope', { count: lineLimit, formattedCount: lineLimit.toLocaleString() })}{stream.dropped > 0 && <> · {t('log.meta.dropped', { count: stream.dropped })}</>}</span>
      <div><button aria-pressed={wrap} onClick={() => setWrap(!wrap)}>{t('log.action.wrap')}: {t(wrap ? 'log.on' : 'log.off')}</button><button aria-label={t('log.action.font_down')} disabled={font <= 12} onClick={() => setFont(font - 1)}>A−</button><span>{font}</span><button aria-label={t('log.action.font_up')} disabled={font >= 18} onClick={() => setFont(font + 1)}>A+</button></div>
    </footer>
    <Modal zIndex={1200} open={!!selected} title={t('log.action.context')} onCancel={() => setSelected(undefined)} footer={<Button icon={<CopyOutlined />} onClick={() => void copy(context.map(line => line.text).join('\n'))}>{t('log.action.copy_context')}</Button>} width={900}>
      <p className={styles.meta}>{datakit?.host_name} · {source} · {t('log.meta.context_scope')}</p>
      <div className={styles.contextLines}>{context.map(line => <pre key={line.id} className={line.id === selected?.id ? styles.selected : ''}>{stream.lines.indexOf(line) + 1}  {line.text}</pre>)}</div>
    </Modal>
  </section>
}
