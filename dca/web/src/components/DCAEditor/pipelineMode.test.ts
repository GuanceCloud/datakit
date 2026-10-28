import CodeMirror from 'codemirror'
import './pipelineMode'

describe('Pipeline syntax highlighting', () => {
  const mode = CodeMirror.getMode({ indentUnit: 2 }, 'pipeline')
  it('reaches the end of an unfinished string without blocking typing', () => {
    const state = CodeMirror.startState(mode) as { quote: string }
    const stream = new CodeMirror.StringStream('"unfinished')
    expect(mode.token(stream, state)).toBe('string')
    expect(stream.eol()).toBe(true)
    expect(state.quote).toBe('"')
  })
  it('closes a continued string and resumes tokenizing expressions', () => {
    const state = { quote: '`' }
    const stream = new CodeMirror.StringStream('` true')
    expect(mode.token(stream, state)).toBe('string')
    expect(state.quote).toBe('')
    expect(stream.pos).toBe(1)
    mode.token(stream, state)
    expect(mode.token(stream, state)).toBe('atom')
    expect(stream.eol()).toBe(true)
  })
})
