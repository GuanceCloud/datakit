import CodeMirror, { Editor } from 'codemirror'

export function editorKeys(onSave: () => void, onFind: (editor: Editor) => void, onReplace = onFind) {
  return {
    Tab: (editor: Editor) => {
      if (editor.getOption('readOnly')) return CodeMirror.Pass
      if (editor.somethingSelected()) editor.indentSelection('add')
      else editor.execCommand('insertSoftTab')
    },
    'Shift-Tab': (editor: Editor) => {
      if (editor.getOption('readOnly')) return CodeMirror.Pass
      editor.indentSelection('subtract')
    },
    Enter: 'newlineAndIndent',
    'Ctrl-Z': 'undo', 'Cmd-Z': 'undo',
    'Ctrl-Y': 'redo', 'Ctrl-Shift-Z': 'redo', 'Shift-Cmd-Z': 'redo',
    'Ctrl-S': onSave, 'Cmd-S': onSave,
    'Ctrl-F': onFind, 'Cmd-F': onFind,
    'Ctrl-H': onReplace, 'Cmd-Alt-F': onReplace,
  }
}
