import CodeMirror from 'codemirror'

// Pipeline uses its own expression language; TOML's table highlighting is misleading here.
CodeMirror.defineMode('pipeline', () => ({
  startState: () => ({ quote: '' }),
  token(stream, state) {
    if (!state.quote && stream.eatSpace()) return null
    if (!state.quote && stream.match(/^#.*/)) return 'comment'
    if (!state.quote && stream.match(/^(?:true|false|null|nil)\b/)) return 'atom'
    if (!state.quote && stream.match(/^(?:if|else|for|in|break|continue|return)\b/)) return 'keyword'
    if (!state.quote && stream.match(/^-?\d+(?:\.\d+)?\b/)) return 'number'
    if (!state.quote && stream.match(/^[a-zA-Z_][\w.]*\s*(?=\()/)) return 'def'
    if (!state.quote) {
      const first = stream.next()
      if (first === '"' || first === "'" || first === '`') state.quote = first
      else return null
    }
    let escaped = false
    while (!stream.eol()) {
      const ch = stream.next()
      if (ch === state.quote && !escaped) { state.quote = ''; break }
      escaped = !escaped && ch === '\\'
    }
    return 'string'
  },
  lineComment: '#',
  closeBrackets: '()[]{}\'\'""',
}))
