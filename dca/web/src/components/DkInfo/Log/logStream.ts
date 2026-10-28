export const MAX_LINE_COUNT = 10000
export const MAX_BUFFER_CHARS = 20 * 1024 * 1024
export type LogLevel = 'ERROR' | 'WARN' | 'DEBUG' | 'INFO' | 'TRACE' | 'FATAL' | 'PANIC'
export type LogLine = { id: number; entry: number; text: string; bytes?: number; offset?: number; file?: string; level?: LogLevel }

export function maskSensitiveLogLine(line: string): string {
  return line.replace(/([?&](?:token|key|kv|secret|password|passwd|auth|credential)=)([^&\s]+)/gi, '$1******')
    .replace(/((?:token|key|kv|secret|password|passwd|auth|credential)\s*[:=]\s*)(["']?)([^"',\s]+)/gi, '$1$2******')
}

// Parse the header, never words such as ERROR in the message body.
export function logHeader(text: string): { header: boolean; level?: LogLevel } {
  const timestamp = /^(?:\[GIN\]\s*)?\[?\d{4}[-/]\d{2}[-/]\d{2}[T\s]/.test(text)
  const match = text.match(/^(?:\[?\d{4}[-/]\d{2}[-/]\d{2}[T\s][\d:.,+Z -]+\]?\s+)?\[?(TRACE|DEBUG|INFO|WARN|ERROR|FATAL|PANIC)\]?(?:\s|$)/i)
  return { header: timestamp || !!match, level: match?.[1].toUpperCase() as LogLevel | undefined }
}

function utf8Size(text: string): number {
  let size = 0
  for (const char of text) { const code = char.codePointAt(0)!; size += code <= 0x7f ? 1 : code <= 0x7ff ? 2 : code <= 0xffff ? 3 : 4 }
  return size
}

export class LogLineBuffer {
  private tail = ''
  private skipping = false
  private nextID = 0
  private entry = 0
  private level?: LogLevel
  dropped = 0

  resetPartial() { this.tail = ''; this.skipping = false; this.level = undefined }

  push(chunk: string): LogLine[] {
    const parts = (this.tail + chunk).split('\n')
    this.tail = parts.pop() || ''
    const lines: LogLine[] = []
    for (let text of parts) {
      if (this.skipping) { this.skipping = false; continue }
      if (text.length > MAX_BUFFER_CHARS) { this.dropped++; continue }
      text = text.replace(/\r$/, '')
      const header = logHeader(text)
      if (header.header || !this.entry) { this.entry = this.nextID + 1; this.level = header.level }
      const masked = maskSensitiveLogLine(text)
      lines.push({ id: ++this.nextID, entry: this.entry, text: masked, bytes: utf8Size(masked), level: this.level })
    }
    if (this.tail.length > MAX_BUFFER_CHARS) { this.tail = ''; this.skipping = true; this.dropped++ }
    return lines
  }
}

export function boundedLogs(lines: LogLine[], limit = MAX_LINE_COUNT, newest = true): { lines: LogLine[]; dropped: number } {
  if (!newest) {
    let bytes = 0, end = 0
    while (end < Math.min(limit, lines.length)) { bytes += lines[end].bytes ?? utf8Size(lines[end].text); if (bytes > MAX_BUFFER_CHARS) break; end++ }
    return { lines: lines.slice(0, end), dropped: lines.length - end }
  }
  let start = Math.max(0, lines.length - limit)
  let size = 0
  for (let i = lines.length - 1; i >= start; i--) {
    size += lines[i].bytes ?? utf8Size(lines[i].text)
    if (size > MAX_BUFFER_CHARS) { start = i + 1; break }
  }
  return { lines: lines.slice(start), dropped: start }
}

export function filterLogs(lines: LogLine[], level: string, query: string): LogLine[] {
  const eligible = lines.filter(line => level === 'ALL' || line.level === level)
  if (!query) return eligible
  const entries = new Set(eligible.filter(line => line.text.toLowerCase().includes(query)).map(line => line.entry))
  return eligible.filter(line => entries.has(line.entry))
}

export function prependLogPage(text: string, offsets: number[], file: string, current: LogLine[]): LogLine[] {
  const previous = new LogLineBuffer().push(text)
  const base = Math.min(0, current[0]?.id || 0) - previous.length - 1
  const older = previous.map((line, i) => ({ ...line, id: base + line.id, entry: base + line.entry, offset: offsets[i], file }))
  const last = older[older.length - 1]
  if (last && current[0] && !logHeader(current[0].text).header) {
    const entry = current[0].entry
    current = current.map(line => line.entry === entry ? { ...line, entry: last.entry, level: last.level } : line)
  }
  return [...older, ...current]
}
