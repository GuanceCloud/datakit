import { ReactNode, useEffect, useRef, useState } from 'react'
import { Editor, TextMarker } from 'codemirror'
import 'codemirror/addon/search/searchcursor'
import toml from 'toml'
import { useTranslation } from 'react-i18next'
import { Dropdown, message, Typography } from 'antd'
import DCAEditor from './DCAEditor'
import { alertError } from 'src/helper/helper'
import './EditorWorkspace.scss'

interface Props {
  name: string
  path?: string
  category?: string
  value: string
  setValue: (value: string) => void
  readOnly: boolean
  dirty: boolean
  language?: 'toml' | 'pipeline'
  onSave?: () => void | Promise<unknown>
  actions: ReactNode | ((save: () => Promise<void>, saving: boolean) => ReactNode)
  notice?: ReactNode
  comparison?: string
  sidePanel?: ReactNode
  toolbarActions?: ReactNode
  contextLabel?: string
  moreActions?: { key: string, label: string, onClick: () => void, disabled?: boolean, danger?: boolean }[]
}

export default function EditorWorkspace({ name, path, category, value, setValue, readOnly, dirty,
  language = 'toml', onSave, actions, notice, comparison, sidePanel, toolbarActions, contextLabel, moreActions }: Props) {
  const { t } = useTranslation()
  const label = (key: string) => t(`editor_workspace.${key}`)
  const [editor, setEditor] = useState<Editor>()
  const [findOpen, setFindOpen] = useState(false)
  const [query, setQuery] = useState('')
  const [replacement, setReplacement] = useState('')
  const [matches, setMatches] = useState(0)
  const [wrap, setWrap] = useState(false)
  const [font, setFont] = useState(14)
  const [focus, setFocus] = useState(false)
  const [position, setPosition] = useState({ line: 0, ch: 0 })
  const [validation, setValidation] = useState<{ message: string, line?: number, valid?: boolean }>()
  const [saving, setSaving] = useState(false)
  const savingRef = useRef(false)
  const searchInput = useRef<HTMLInputElement>(null)
  const marks = useRef<TextMarker[]>([])
  const hasSidePanel = !!sidePanel

  useEffect(() => {
    if (!editor) return
    const update = () => {
      const cursor = editor.getCursor()
      setPosition(previous => previous.line === cursor.line && previous.ch === cursor.ch ? previous : cursor)
    }
    editor.on('cursorActivity', update)
    const surface = editor.getWrapperElement().parentElement
    const observer = typeof ResizeObserver !== 'undefined' ? new ResizeObserver(() => editor.refresh()) : undefined
    if (surface) observer?.observe(surface)
    return () => { editor.off('cursorActivity', update); observer?.disconnect() }
  }, [editor])

  useEffect(() => {
    if (!editor) return
    editor.getWrapperElement().style.fontSize = `${font}px`
    editor.refresh()
  }, [editor, font, focus, comparison, hasSidePanel])

  useEffect(() => { if (findOpen) searchInput.current?.focus() }, [findOpen])
  useEffect(() => { setValidation(undefined) }, [value])
  useEffect(() => {
    if (!editor || validation?.line === undefined) return
    const line = editor.addLineClass(validation.line, 'background', 'dca-editor-error-line')
    return () => { editor.removeLineClass(line, 'background', 'dca-editor-error-line') }
  }, [editor, validation])
  useEffect(() => {
    if (!editor) return
    editor.operation(() => {
      marks.current.forEach(mark => mark.clear())
      marks.current = []
      if (query && findOpen) {
        const cursor = editor.getSearchCursor(query)
        while (cursor.findNext()) marks.current.push(editor.markText(cursor.from(), cursor.to(), { className: 'dca-search-match' }))
      }
    })
    setMatches(marks.current.length)
    return () => { editor.operation(() => { marks.current.forEach(mark => mark.clear()); marks.current = [] }) }
  }, [editor, value, query, findOpen])

  const validate = () => {
    try {
      toml.parse(value)
      setValidation({ message: label('valid'), valid: true })
      return true
    } catch (error: any) {
      setValidation({ message: `${label('line')} ${error.line || 1}: ${error.message}`, line: Math.max(0, (error.line || 1) - 1) })
      return false
    }
  }
  const save = async () => {
    if (readOnly || !onSave || savingRef.current) return
    if (language === 'toml' && !validate()) return
    savingRef.current = true
    setSaving(true)
    try { await onSave() } catch (error) { alertError(error) }
    finally { savingRef.current = false; setSaving(false) }
  }
  const find = (backwards = false) => {
    if (!editor || !query) return
    let cursor = editor.getSearchCursor(query, editor.getCursor(backwards ? 'from' : 'to'))
    if (!(backwards ? cursor.findPrevious() : cursor.findNext())) {
      cursor = editor.getSearchCursor(query, backwards ? { line: editor.lastLine(), ch: editor.getLine(editor.lastLine()).length } : { line: 0, ch: 0 })
      if (!(backwards ? cursor.findPrevious() : cursor.findNext())) return
    }
    editor.setSelection(cursor.from(), cursor.to())
    editor.scrollIntoView({ from: cursor.from(), to: cursor.to() }, 40)
  }
  const replace = (all: boolean) => {
    if (!editor || readOnly || savingRef.current || !query) return
    if (all) {
      editor.operation(() => {
        const cursor = editor.getSearchCursor(query)
        while (cursor.findNext()) cursor.replace(replacement)
      })
    } else if (editor.getSelection() === query) {
      editor.replaceSelection(replacement, 'end', '+replace')
      find()
    } else find()
  }
  const closeFind = () => { setFindOpen(false); editor?.focus() }
  const openFind = () => { setFindOpen(true); searchInput.current?.focus() }

  return <section className={`dca-editor-workspace${focus ? ' is-focus' : ''}`} aria-label={label('workspace')} aria-busy={saving}>
    {focus && <div className="dca-editor-focus-context"><button type="button" onClick={() => setFocus(false)}>← {label('back_workspace')}</button><span>{contextLabel || name}</span></div>}
    <header className="dca-editor-header">
      <div className="dca-editor-identity">
        <div className="dca-editor-title"><strong>{name}</strong>{category && <span className="dca-editor-category">{category}</span>}
          <span className={`dca-editor-state${dirty ? ' is-dirty' : ''}`}>{label(readOnly ? 'readonly' : dirty ? 'unsaved' : 'editing')}</span></div>
        {path && <Typography.Text className="dca-editor-path" ellipsis={{ tooltip: path }} copyable={{ text: path, onCopy: () => message.success(label('path_copied')) }}>{path}</Typography.Text>}
      </div>
      <div className="dca-editor-actions">{typeof actions === 'function' ? actions(save, saving) : actions}
        {!!moreActions?.length && <Dropdown trigger={['click']} menu={{ items: moreActions.map(({ key, label, disabled, danger }) => ({ key, label, disabled, danger })), onClick: ({ key }) => moreActions.find(action => action.key === key)?.onClick() }}>
          <button className="dca-editor-more" type="button" aria-label={label('more')}>···</button>
        </Dropdown>}
      </div>
    </header>
    {notice && <div className="dca-editor-notice">{notice}</div>}
    <div className="dca-editor-toolbar">
      <div><button type="button" onClick={() => setFindOpen(open => !open)}>{label('find_replace')}</button>
        {language === 'toml' && <button type="button" onClick={validate}>{label('validate')}</button>}</div>
      <div>{toolbarActions}<button type="button" aria-pressed={focus} onClick={() => setFocus(!focus)}>{label(focus ? 'exit_focus' : 'focus')}</button></div>
    </div>
    {findOpen && <div className="dca-editor-find" onKeyDown={event => {
      if (event.key === 'Escape') { event.preventDefault(); closeFind() }
      if (event.key === 'Enter') { event.preventDefault(); find(event.shiftKey) }
    }}>
      <input ref={searchInput} aria-label={label('find')} placeholder={label('find')} value={query} onChange={event => setQuery(event.target.value)} />
      <span aria-live="polite">{matches} {label('matches')}</span>
      <button type="button" onClick={() => find(true)}>{label('previous')}</button><button type="button" onClick={() => find()}>{label('next')}</button>
      {!readOnly && <><input aria-label={label('replace')} placeholder={label('replace')} value={replacement} onChange={event => setReplacement(event.target.value)} />
        <button type="button" disabled={saving} onClick={() => replace(false)}>{label('replace')}</button><button type="button" disabled={saving} onClick={() => replace(true)}>{label('replace_all')}</button></>}
      <button type="button" onClick={closeFind}>{label('close')}</button>
    </div>}
    {validation && <div className={`dca-editor-validation ${validation.valid ? 'is-valid' : 'is-error'}`} role={validation.valid ? 'status' : 'alert'}>
      <span>{validation.message}</span>{validation.line !== undefined && <button type="button" onClick={() => {
        editor?.focus(); editor?.setCursor(validation.line || 0, 0); editor?.scrollIntoView({ line: validation.line || 0, ch: 0 }, 40)
      }}>{label('locate')}</button>}
    </div>}
    <div className={`dca-editor-panes${comparison !== undefined || sidePanel ? ' is-split' : ''}`}>
      <div className="dca-editor-primary">
        {comparison !== undefined && <div className="dca-editor-pane-label">{name}</div>}
        <DCAEditor value={value} setValue={setValue} editorOptions={{ readOnly: readOnly || saving, mode: language, lineWrapping: wrap }}
          editorDidMount={setEditor} onSave={save} onFind={openFind} ariaLabel={`${name} ${label('content')}`} />
      </div>
      {comparison !== undefined && <div className="dca-editor-comparison"><div className="dca-editor-pane-label">{label('official_sample')} · {label('readonly')}</div>
        <DCAEditor value={comparison} editorOptions={{ readOnly: true, mode: language, lineWrapping: wrap }} ariaLabel={label('official_sample')} />
      </div>}
      {sidePanel && <aside className="dca-editor-side-panel">{sidePanel}</aside>}
    </div>
    <footer className="dca-editor-status"><span>{label(saving ? 'saving' : readOnly ? 'readonly' : 'editing')} · {label('line')} {position.line + 1}, {label('column')} {position.ch + 1}</span>
      <span>{language === 'toml' ? 'TOML' : 'Pipeline'} · UTF-8 · {value.includes('\r\n') ? 'CRLF' : 'LF'}</span>
      <span className="dca-editor-shortcuts">Tab / Shift+Tab · Ctrl+S · {label('escape_tab')}</span>
      <div><button type="button" aria-pressed={wrap} onClick={() => setWrap(!wrap)}>{label('wrap')}: {label(wrap ? 'on' : 'off')}</button><button type="button" aria-label={label('font_down')} disabled={font <= 12} onClick={() => setFont(font - 1)}>A−</button><span>{font}</span>
        <button type="button" aria-label={label('font_up')} disabled={font >= 18} onClick={() => setFont(font + 1)}>A+</button></div>
    </footer>
  </section>
}
