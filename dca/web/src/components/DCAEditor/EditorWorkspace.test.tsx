import { fireEvent, render, screen, waitFor } from '@testing-library/react'
import EditorWorkspace from './EditorWorkspace'

let mockEditorProps: any
jest.mock('./DCAEditor', () => ({ __esModule: true, default: (props: any) => {
  mockEditorProps = props
  return <textarea aria-label="script" readOnly={props.editorOptions.readOnly} value={props.value} onChange={event => props.setValue(event.target.value)} />
} }))
jest.mock('react-i18next', () => ({ useTranslation: () => ({ t: (key: string) => key }) }))
jest.mock('src/helper/helper', () => ({ alertError: jest.fn() }))

const props = { name: 'router.conf', path: '/conf/router.conf', value: 'interval = "10s"', setValue: jest.fn(), readOnly: false, dirty: true,
  actions: (save: () => Promise<void>) => <button onClick={save}>save file</button> }

describe('editor workspace save protections', () => {
  it('keeps invalid TOML drafts and blocks saving with an inline error', async () => {
    const save = jest.fn()
    render(<EditorWorkspace {...props} value={'interval = "unterminated'} onSave={save} />)
    fireEvent.click(screen.getByText('save file'))
    expect(await screen.findByRole('alert')).toHaveTextContent('editor_workspace.line')
    expect(screen.getByRole('textbox', { name: 'script' })).toHaveValue('interval = "unterminated')
    expect(save).not.toHaveBeenCalled()
  })
  it('blocks repeated saves until the existing request completes', async () => {
    let complete!: () => void
    const save = jest.fn(() => new Promise<void>(resolve => { complete = resolve }))
    render(<EditorWorkspace {...props} onSave={save} />)
    fireEvent.click(screen.getByText('save file'))
    fireEvent.click(screen.getByText('save file'))
    expect(save).toHaveBeenCalledTimes(1)
    expect(screen.getByRole('textbox', { name: 'script' })).toHaveAttribute('readonly')
    complete()
    await waitFor(() => expect(screen.getByLabelText('editor_workspace.workspace')).toHaveAttribute('aria-busy', 'false'))
    expect(screen.getByRole('textbox', { name: 'script' })).not.toHaveAttribute('readonly')
  })
  it('locks replacement during a pending save and restores editing after a failure', async () => {
    let fail!: (error: Error) => void
    const save = jest.fn(() => new Promise<void>((resolve, reject) => { fail = reject }))
    render(<EditorWorkspace {...props} onSave={save} />)
    fireEvent.click(screen.getByText('editor_workspace.find_replace'))
    fireEvent.click(screen.getByText('save file'))
    expect(screen.getByRole('textbox', { name: 'script' })).toHaveAttribute('readonly')
    expect(screen.getByRole('button', { name: 'editor_workspace.replace' })).toBeDisabled()
    expect(screen.getByRole('button', { name: 'editor_workspace.replace_all' })).toBeDisabled()
    fail(new Error('save failed'))
    await waitFor(() => expect(screen.getByRole('textbox', { name: 'script' })).not.toHaveAttribute('readonly'))
    expect(screen.getByRole('textbox', { name: 'script' })).toHaveValue(props.value)
  })
  it('never applies TOML validation to Pipeline scripts and respects readonly shortcut saves', async () => {
    const save = jest.fn()
    const view = render(<EditorWorkspace {...props} language="pipeline" value={'grok(_, "%{DATA:msg}")'} onSave={save} />)
    fireEvent.click(screen.getByText('save file'))
    expect(save).toHaveBeenCalledTimes(1)
    await waitFor(() => expect(screen.getByLabelText('editor_workspace.workspace')).toHaveAttribute('aria-busy', 'false'))
    view.rerender(<EditorWorkspace {...props} language="pipeline" readOnly onSave={save} />)
    mockEditorProps.onSave()
    expect(save).toHaveBeenCalledTimes(1)
    expect(screen.queryByText('editor_workspace.validate')).not.toBeInTheDocument()
  })
})
