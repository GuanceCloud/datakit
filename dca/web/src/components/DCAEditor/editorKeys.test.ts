import CodeMirror from 'codemirror'
import { editorKeys } from './editorKeys'

describe('editor indentation keys', () => {
  const editor = (selected = false, readOnly = false) => ({
    getOption: jest.fn(() => readOnly), somethingSelected: jest.fn(() => selected),
    indentSelection: jest.fn(), execCommand: jest.fn(),
  })
  it('inserts spaces at the cursor and indents the whole selection when present', () => {
    const keys = editorKeys(jest.fn(), jest.fn())
    const single = editor()
    keys.Tab(single as any)
    expect(single.execCommand).toHaveBeenCalledWith('insertSoftTab')
    expect(single.indentSelection).not.toHaveBeenCalled()
    const multiple = editor(true)
    keys.Tab(multiple as any)
    expect(multiple.indentSelection).toHaveBeenCalledWith('add')
    keys['Shift-Tab'](multiple as any)
    expect(multiple.indentSelection).toHaveBeenCalledWith('subtract')
  })
  it('does not modify read-only files with indentation shortcuts', () => {
    const keys = editorKeys(jest.fn(), jest.fn())
    const readonly = editor(true, true)
    expect(keys.Tab(readonly as any)).toBe(CodeMirror.Pass)
    expect(keys['Shift-Tab'](readonly as any)).toBe(CodeMirror.Pass)
    expect(readonly.execCommand).not.toHaveBeenCalled()
    expect(readonly.indentSelection).not.toHaveBeenCalled()
  })
})
