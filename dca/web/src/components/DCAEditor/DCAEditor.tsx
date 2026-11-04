import { ICodeMirror } from 'react-codemirror2'
import CodeMirror, { EditorConfiguration, EditorFromTextArea } from 'codemirror'
import { useEffect, useMemo, useRef } from 'react'
import { editorKeys } from './editorKeys'
import './pipelineMode'
import 'codemirror/lib/codemirror.css'
import 'codemirror/theme/base16-light.css'
import 'codemirror/mode/toml/toml'
import 'codemirror/mode/yaml/yaml'
import 'codemirror/mode/javascript/javascript'
import 'codemirror/addon/selection/active-line'
import 'codemirror/addon/scroll/scrollpastend'
import 'codemirror/addon/edit/closebrackets'
import 'codemirror/addon/edit/matchbrackets'
import 'codemirror/addon/search/search'
import 'codemirror/addon/dialog/dialog.css'

export interface DCAEditorProps extends ICodeMirror {
  value: string
  setValue?: (value: string) => void
  editorOptions?: EditorConfiguration
  onSave?: () => void
  onFind?: () => void
  ariaLabel?: string
  focusOnEdit?: boolean
}
export interface DCAEditorConfiguration extends EditorConfiguration { }

const defaultOptions: DCAEditorConfiguration = {
  mode: 'toml', lineNumbers: true, lineWrapping: true, dragDrop: false, readOnly: true,
  indentUnit: 2, tabSize: 2, indentWithTabs: false, autoCloseBrackets: true,
  matchBrackets: true, styleActiveLine: true,
}

export default function DCAEditor(props: DCAEditorProps) {
  const input = useRef<HTMLTextAreaElement>(null)
  const instance = useRef<EditorFromTextArea>()
  const callbacks = useRef(props)
  callbacks.current = props
  const syncing = useRef(false)
  const releaseTab = useRef(false)
  const extraKeys = useMemo(() => ({
    ...editorKeys(() => callbacks.current.onSave?.(),
      (editor) => {
        if (callbacks.current.onFind) callbacks.current.onFind()
        else editor.execCommand('findPersistent')
      },
      (editor) => {
        if (callbacks.current.onFind) callbacks.current.onFind()
        else editor.execCommand(editor.getOption('readOnly') ? 'findPersistent' : 'replace')
      }),
    ...(typeof props.editorOptions?.extraKeys === 'object' ? props.editorOptions.extraKeys : {}),
  }), [props.editorOptions?.extraKeys])

  useEffect(() => {
    if (!input.current) return
    const initial = callbacks.current
    const editor = CodeMirror.fromTextArea(input.current, { ...defaultOptions, ...initial.editorOptions, screenReaderLabel: initial.ariaLabel || 'Code editor' })
    instance.current = editor
    editor.setValue(initial.value)
    editor.clearHistory()
    editor.setCursor(0)
    editor.addOverlay({ token(stream) {
      if (stream.match(/\{\{[^}]*}}/)) return 'notelink'
      while (!stream.eol()) { stream.next(); if (stream.match('{{', false)) break }
      return null
    } })
    // Synchronize after an entire operation. Cancelling each beforeChange breaks
    // paired characters, multi-line indentation, and grouped replacements.
    const change = () => {
      if (!syncing.current) callbacks.current.setValue?.(editor.getValue())
    }
    const keydown = (_: unknown, event: KeyboardEvent & { codemirrorIgnore?: boolean }) => {
      if (event.key === 'Escape') releaseTab.current = true
      else if (event.key === 'Tab' && (releaseTab.current || editor.getOption('readOnly'))) {
        event.codemirrorIgnore = true
        releaseTab.current = false
      } else if (!['Tab', 'Shift'].includes(event.key)) releaseTab.current = false
    }
    editor.on('changes', change)
    editor.on('keydown', keydown)
    initial.editorDidMount?.(editor, initial.value, () => {})
    return () => {
      editor.off('changes', change)
      editor.off('keydown', keydown)
      editor.toTextArea()
      instance.current = undefined
    }
  }, [])

  useEffect(() => {
    const editor = instance.current
    if (!editor) return
    const wasReadonly = editor.getOption('readOnly')
    const options = { ...defaultOptions, ...props.editorOptions,
      cursorBlinkRate: props.editorOptions?.readOnly === false ? 500 : 0,
      screenReaderLabel: props.ariaLabel || 'Code editor',
      extraKeys,
    }
    Object.entries(options).forEach(([key, value]) => {
      const option = key as keyof EditorConfiguration
      // CodeMirror deliberately reloads its language even for an unchanged mode.
      // Cursor/status renders must not restart syntax highlighting for the document.
      if (editor.getOption(option) !== value) editor.setOption(option, value)
    })
    if (wasReadonly && !options.readOnly && props.focusOnEdit !== false) editor.focus()
  }, [props.editorOptions, props.ariaLabel, props.focusOnEdit, extraKeys])

  useEffect(() => {
    const editor = instance.current
    if (!editor || editor.getValue() === props.value) return
    syncing.current = true
    editor.setValue(props.value)
    editor.clearHistory()
    syncing.current = false
  }, [props.value])

  return <div className="editor"><textarea ref={input} aria-label={props.ariaLabel || 'Code editor'} /></div>
}
