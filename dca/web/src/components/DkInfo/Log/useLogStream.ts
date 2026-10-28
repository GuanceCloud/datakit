import { useCallback, useEffect, useRef, useState } from 'react'
import { getQueryPath } from 'src/api/api'
import { notifySessionExpired, SESSION_EXPIRED, SESSION_RESTORED } from 'src/api/session'
import { boundedLogs, LogLine, LogLineBuffer, MAX_LINE_COUNT, prependLogPage } from './logStream'

export type LogConnection = 'connecting' | 'connected' | 'disconnected' | 'reconnecting' | 'expired' | 'offline' | 'unavailable'
export default function useLogStream(hostID: string | number | undefined, type: string, paused: boolean, offline: boolean, connID?: string, lineLimit = MAX_LINE_COUNT) {
  const [lines, setLines] = useState<LogLine[]>([])
  const [status, setStatus] = useState<LogConnection>('connecting')
  const [pending, setPending] = useState(0)
  const [dropped, setDropped] = useState(0)
  const [lastReceived, setLastReceived] = useState('')
  const [reconnected, setReconnected] = useState(false)
  const [reason, setReason] = useState('')
  const [historyAvailable, setHistoryAvailable] = useState(false)
  const [historyLoading, setHistoryLoading] = useState(false)
  const [historyError, setHistoryError] = useState('')
  const limitRef = useRef(lineLimit)
  limitRef.current = lineLimit
  const historyVersion = useRef(0)
  const loadOlderRef = useRef<() => Promise<void>>(async () => {})
  const visible = useRef<LogLine[]>([])
  const waiting = useRef<LogLine[]>([])
  const queued = useRef<LogLine[]>([])
  const received = useRef(0)
  const discarded = useRef(0)
  const pausedRef = useRef(paused)
  pausedRef.current = paused
  const parser = useRef(new LogLineBuffer())
  const reconnectRef = useRef<() => void>(() => {})

  const flush = useCallback(() => {
    if (pausedRef.current) {
      const result = boundedLogs([...waiting.current, ...queued.current], limitRef.current)
      waiting.current = result.lines
      discarded.current += result.dropped
    } else {
      const result = boundedLogs([...visible.current, ...waiting.current, ...queued.current], limitRef.current)
      visible.current = result.lines
      discarded.current += result.dropped
      waiting.current = []
      received.current = 0
      setLines(result.lines)
    }
    queued.current = []
    setPending(received.current)
    setDropped(discarded.current + parser.current.dropped)
  }, [])
  useEffect(() => { if (!paused) flush() }, [paused, flush])
  useEffect(() => {
    const display = boundedLogs(visible.current, lineLimit)
    const buffered = boundedLogs(waiting.current, lineLimit)
    visible.current = display.lines; waiting.current = buffered.lines
    discarded.current += display.dropped + buffered.dropped
    setLines(display.lines); setDropped(discarded.current + parser.current.dropped)
  }, [lineLimit])

  useEffect(() => {
    visible.current = []; waiting.current = []; queued.current = []
    received.current = 0; discarded.current = 0; parser.current = new LogLineBuffer()
    setLines([]); setPending(0); setDropped(0); setLastReceived(''); setReason(''); setReconnected(false); setHistoryAvailable(false); setHistoryError(''); setHistoryLoading(false)
  }, [hostID, type])

  useEffect(() => {
    if (hostID === undefined) return
    let currentHostID = hostID
    let streamFile = ''
    let historyBusy = false
    const historyAbort = new AbortController()
    let active = true
    let suspended = false
    let attempts = 0
    let generation = 0
    let socket: WebSocket | undefined
    let retryTimer: ReturnType<typeof setTimeout> | undefined
    let batchTimer: ReturnType<typeof setTimeout> | undefined
    const probe = new AbortController()
    const setConnection = (value: LogConnection) => { if (active) setStatus(value) }
    const stop = () => {
      generation++
      clearTimeout(retryTimer)
      socket?.close()
    }
    const expired = () => { suspended = true; stop(); setConnection('expired') }
    const connect = (reconnect = false) => {
      stop()
      if (!active || suspended || offline) return
      if (reconnect) setReconnected(true)
      parser.current.resetPartial()
      setConnection(reconnect ? 'reconnecting' : 'connecting')
      const current = ++generation
      const conn = new WebSocket(getQueryPath('/api/datakit/ws/log', { datakit_id: currentHostID, type, format: 'lines-v2' }))
      socket = conn
      const valid = () => active && current === generation
      let failed = false
      const fail = () => {
        if (!valid() || failed) return
        failed = true
        setConnection('disconnected')
        // A failed WS handshake cannot expose its HTTP status to JavaScript.
        // Probe the existing authenticated endpoint before retrying.
        void (async () => {
          try {
            const response = await fetch(getQueryPath('/api/console/currentAccount'), { signal: probe.signal })
            const data = await response.json()
            if (!valid()) return
            if (notifySessionExpired(data, response.status)) { expired(); return }
            // Registration can replace a database row after a DCA restart.
            // Resolve only the exact existing connection identity within this workspace.
            if (connID) {
              const hosts = await fetch(getQueryPath('/api/datakit/listByID', { conn_ids: connID }), { signal: probe.signal })
              const result = await hosts.json()
              if (!valid()) return
              if (notifySessionExpired(result, hosts.status)) { expired(); return }
              const host = Array.isArray(result.content) ? result.content.find(item => item.conn_id === connID) : undefined
              if (host) currentHostID = host.id
            }
          } catch { /* A transient network failure follows the bounded retry policy. */ }
          if (!valid() || suspended) return
          if (attempts >= 5) return
          const delay = Math.min(30000, 1000 * 2 ** attempts++)
          setConnection('reconnecting')
          retryTimer = setTimeout(() => connect(true), delay)
        })()
      }
      conn.addEventListener('open', () => { if (valid()) setConnection('connected') })
      conn.addEventListener('close', fail)
      conn.addEventListener('error', fail)
      conn.addEventListener('message', event => {
        if (!valid()) return
        let text = String(event.data)
        let offsets: number[] | undefined
        let snapshot = false
        try {
          const frame = JSON.parse(text)
          if (frame.protocol === 'dca-log-v1') {
            if (frame.kind === 'error') {
              if (['stdout.not.supported', 'dca.log.file.invalid', 'dca.log.file.seek.error', 'log.line.too.large'].includes(frame.code)) {
                suspended = true; setReason(String(frame.code)); stop(); setConnection('unavailable')
              } else { fail(); conn.close() }
              return
            }
            if (!['lines', 'page'].includes(frame.kind) || typeof frame.text !== 'string') return
            if (frame.kind === 'page') {
              snapshot = true
              streamFile = frame.file || ''
              setHistoryAvailable(!!streamFile); setHistoryError('')
            }
            offsets = Array.isArray(frame.offsets) ? frame.offsets : undefined
            text = frame.text
          }
        } catch { /* Older DCA servers send plain text. */ }
        if (!valid()) return
        setConnection('connected')
        attempts = 0
        setLastReceived(new Date().toLocaleTimeString())
        const existing = snapshot ? new Set([...visible.current, ...waiting.current, ...queued.current].filter(line => line.file === streamFile).map(line => line.offset)) : undefined
        const incoming = parser.current.push(text).map((line, i) => ({ ...line, offset: offsets?.[i], file: streamFile || undefined })).filter(line => !existing || line.offset === undefined || !existing.has(line.offset))
        if (!incoming.length) return
        received.current += incoming.length
        const result = boundedLogs([...queued.current, ...incoming], limitRef.current)
        queued.current = result.lines; discarded.current += result.dropped
        if (!batchTimer) batchTimer = setTimeout(() => { batchTimer = undefined; if (active) flush() }, 100)
      })
    }
    loadOlderRef.current = async () => {
      const oldest = visible.current[0]
      if (historyBusy || !oldest?.file || oldest.offset === undefined || oldest.offset <= 0) return
      const version = ++historyVersion.current
      historyBusy = true; setHistoryLoading(true); setHistoryError('')
      try {
        const response = await fetch(getQueryPath('/api/datakit/log/page', { datakit_id: currentHostID, type, limit: 1000, before: oldest.offset, file: oldest.file }), { signal: historyAbort.signal })
        const result = await response.json()
        if (!active || version !== historyVersion.current) return
        if (notifySessionExpired(result, response.status)) { expired(); return }
        if (!response.ok || result.success !== true) throw new Error(result.errorCode || 'log.page.failed')
        const page = result.content
        if (page.file !== oldest.file || page.end !== oldest.offset || !Array.isArray(page.offsets) || typeof page.text !== 'string') throw new Error('log.cursor.stale')
        const merged = boundedLogs(prependLogPage(page.text, page.offsets, page.file, visible.current), limitRef.current, false)
        visible.current = merged.lines; discarded.current += merged.dropped
        setLines(merged.lines); setDropped(discarded.current + parser.current.dropped)
      } catch (error) { if (active && version === historyVersion.current) setHistoryError(error instanceof Error ? error.message : 'log.page.failed') }
      finally { historyBusy = false; if (active && version === historyVersion.current) setHistoryLoading(false) }
    }
    reconnectRef.current = () => { suspended = false; attempts = 0; setReason(''); connect(true) }
    const restored = () => { suspended = false; attempts = 0; connect(true) }
    window.addEventListener(SESSION_EXPIRED, expired)
    window.addEventListener(SESSION_RESTORED, restored)
    if (offline) setConnection('offline')
    else connect()
    return () => {
      active = false; stop(); clearTimeout(batchTimer); probe.abort(); historyAbort.abort()
      window.removeEventListener(SESSION_EXPIRED, expired)
      window.removeEventListener(SESSION_RESTORED, restored)
      reconnectRef.current = () => {}; loadOlderRef.current = async () => {}
    }
  }, [hostID, type, offline, flush, connID])

  const clear = () => {
    historyVersion.current++; setHistoryLoading(false)
    visible.current = []; waiting.current = []; queued.current = []; received.current = 0; discarded.current = 0
    parser.current.resetPartial(); parser.current.dropped = 0
    setLines([]); setPending(0); setDropped(0); setHistoryError(''); setHistoryAvailable(false)
  }
  return { lines, status, pending, dropped, historyLoading, historyError, canLoadOlder: historyAvailable && (lines[0]?.offset || 0) > 0, loadOlder: () => loadOlderRef.current(), lastReceived, reconnected, reason, clear, reconnect: () => reconnectRef.current() }
}
