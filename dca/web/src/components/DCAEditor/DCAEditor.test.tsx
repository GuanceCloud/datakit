import { act, render } from '@testing-library/react'
import CodeMirror from 'codemirror'
import DCAEditor from './DCAEditor'

describe('CodeMirror document synchronization', () => {
  let text: string
  let options: Record<string, any>
  let handlers: Record<string, Function>
  let editor: any

  beforeEach(() => {
    text = ''
    options = {}
    handlers = {}
    editor = {
      getValue: jest.fn(() => text),
      setValue: jest.fn(value => { text = value; handlers.changes?.() }),
      clearHistory: jest.fn(), setCursor: jest.fn(), addOverlay: jest.fn(), focus: jest.fn(), execCommand: jest.fn(),
      getOption: jest.fn(name => options[name]),
      setOption: jest.fn((name, value) => { options[name] = value }),
      on: jest.fn((event, callback) => { handlers[event] = callback }),
      off: jest.fn(), toTextArea: jest.fn(),
    }
    jest.spyOn(CodeMirror, 'fromTextArea').mockImplementation((_, initial) => {
      options = { ...initial }
      return editor
    })
  })
  afterEach(() => jest.restoreAllMocks())

  it('synchronizes completed operations without replacing the document or clearing undo history', () => {
    const setValue = jest.fn()
    const view = render(<DCAEditor value="first" setValue={setValue} />)
    expect(setValue).not.toHaveBeenCalled()
    editor.setValue.mockClear()
    editor.clearHistory.mockClear()
    text = 'first\n  second'
    act(() => handlers.changes())
    expect(setValue).toHaveBeenCalledWith(text)
    view.rerender(<DCAEditor value={text} setValue={setValue} />)
    expect(editor.setValue).not.toHaveBeenCalled()
    expect(editor.clearHistory).not.toHaveBeenCalled()
    view.rerender(<DCAEditor value="saved baseline" setValue={setValue} />)
    expect(editor.setValue).toHaveBeenCalledWith('saved baseline')
    expect(editor.clearHistory).toHaveBeenCalledTimes(1)
    expect(setValue).toHaveBeenCalledTimes(1)
  })

  it('focuses on entering edit mode but preserves search focus on later option updates', () => {
    const view = render(<DCAEditor value="source" editorOptions={{ readOnly: true }} />)
    expect(editor.focus).not.toHaveBeenCalled()
    view.rerender(<DCAEditor value="source" editorOptions={{ readOnly: false }} />)
    expect(editor.focus).toHaveBeenCalledTimes(1)
    view.rerender(<DCAEditor value="source" editorOptions={{ readOnly: false, lineWrapping: false }} />)
    expect(editor.focus).toHaveBeenCalledTimes(1)
    expect(options).toMatchObject({ indentUnit: 2, indentWithTabs: false, readOnly: false, lineWrapping: false })
  })

  it('does not reload syntax mode or keyboard maps on cursor and document status renders', () => {
    const view = render(<DCAEditor value="source" editorOptions={{ readOnly: false, mode: 'pipeline' }} />)
    editor.setOption.mockClear()
    view.rerender(<DCAEditor value="source" editorOptions={{ readOnly: false, mode: 'pipeline' }} />)
    expect(editor.setOption).not.toHaveBeenCalled()
    view.rerender(<DCAEditor value="source" editorOptions={{ readOnly: false, mode: 'toml' }} />)
    expect(editor.setOption.mock.calls).toEqual([['mode', 'toml']])
  })

  it('preserves selector focus when asynchronous configuration loading finishes', () => {
    const view = render(<DCAEditor value="" focusOnEdit={false} editorOptions={{ readOnly: true }} />)
    view.rerender(<DCAEditor value="loaded configuration" focusOnEdit={false} editorOptions={{ readOnly: false }} />)
    expect(editor.focus).not.toHaveBeenCalled()
    expect(editor.getValue()).toBe('loaded configuration')
    expect(options.readOnly).toBe(false)
  })

  it('allows Escape then Tab and readonly Tab to leave the editor', () => {
    render(<DCAEditor value="source" editorOptions={{ readOnly: false }} />)
    const tab: any = { key: 'Tab' }
    handlers.keydown(editor, { key: 'Escape' })
    handlers.keydown(editor, tab)
    expect(tab.codemirrorIgnore).toBe(true)
    const ordinaryTab: any = { key: 'Tab' }
    handlers.keydown(editor, ordinaryTab)
    expect(ordinaryTab.codemirrorIgnore).toBeUndefined()
    options.readOnly = true
    handlers.keydown(editor, ordinaryTab)
    expect(ordinaryTab.codemirrorIgnore).toBe(true)
  })

  it('uses current shortcut callbacks and removes the editor when unmounted', () => {
    const oldSave = jest.fn()
    const newSave = jest.fn()
    const view = render(<DCAEditor value="source" onSave={oldSave} />)
    const keys = options.extraKeys
    view.rerender(<DCAEditor value="source" onSave={newSave} />)
    keys['Ctrl-S']()
    expect(oldSave).not.toHaveBeenCalled()
    expect(newSave).toHaveBeenCalledTimes(1)
    view.unmount()
    expect(editor.off).toHaveBeenCalledWith('changes', expect.any(Function))
    expect(editor.toTextArea).toHaveBeenCalledTimes(1)
  })

  it('opens native search and replacement when a custom search panel is not supplied', () => {
    const view = render(<DCAEditor value="source" editorOptions={{ readOnly: false, mode: 'yaml' }} />)
    for (const key of ['Ctrl-F', 'Cmd-F']) options.extraKeys[key](editor)
    expect(editor.execCommand.mock.calls).toEqual([['findPersistent'], ['findPersistent']])
    editor.execCommand.mockClear()
    for (const key of ['Ctrl-H', 'Cmd-Alt-F']) options.extraKeys[key](editor)
    expect(editor.execCommand.mock.calls).toEqual([['replace'], ['replace']])
    view.rerender(<DCAEditor value="source" editorOptions={{ readOnly: true, mode: 'yaml' }} />)
    editor.execCommand.mockClear()
    options.extraKeys['Ctrl-H'](editor)
    expect(editor.execCommand).toHaveBeenCalledWith('findPersistent')
    expect(editor.execCommand).not.toHaveBeenCalledWith('replace')
  })

  it('keeps find and replace routed to the current custom workspace panel', () => {
    const onFind = jest.fn()
    const view = render(<DCAEditor value="source" onFind={onFind} />)
    for (const key of ['Ctrl-F', 'Cmd-F', 'Ctrl-H', 'Cmd-Alt-F']) options.extraKeys[key](editor)
    expect(onFind).toHaveBeenCalledTimes(4)
    expect(editor.execCommand).not.toHaveBeenCalled()
    const updated = jest.fn()
    view.rerender(<DCAEditor value="source" onFind={updated} />)
    options.extraKeys['Ctrl-F'](editor)
    expect(updated).toHaveBeenCalledTimes(1)
  })
})
