import { fireEvent, render, screen } from '@testing-library/react'
import ResizeBar from './ResizeBar'

describe('ResizeBar', () => {
  it('clamps dragging to bounds and stops listening on mouseup', () => {
    const setWidth = jest.fn()
    render(<ResizeBar oriWidth={200} setWidth={setWidth} maxWidth={260} minWidth={150} />)
    fireEvent.mouseDown(screen.getByRole('separator'), { clientX: 100 })
    fireEvent.mouseMove(document, { clientX: 180 })
    fireEvent.mouseMove(document, { clientX: 400 })
    fireEvent.mouseMove(document, { clientX: -1000 })
    expect(setWidth.mock.calls.map(call => call[0])).toEqual([260, 260, 150])
    fireEvent.mouseUp(document)
    fireEvent.mouseMove(document, { clientX: 120 })
    expect(setWidth).toHaveBeenCalledTimes(3)
  })
  it('supports keyboard resizing and removes an active drag on unmount', () => {
    const setWidth = jest.fn()
    const view = render(<ResizeBar oriWidth={200} setWidth={setWidth} minWidth={200} />)
    fireEvent.keyDown(screen.getByRole('separator'), { key: 'ArrowLeft' })
    expect(setWidth).toHaveBeenLastCalledWith(200)
    fireEvent.keyDown(screen.getByRole('separator'), { key: 'ArrowRight' })
    expect(setWidth).toHaveBeenLastCalledWith(216)
    fireEvent.mouseDown(screen.getByRole('separator'), { clientX: 100 })
    view.unmount()
    fireEvent.mouseMove(document, { clientX: 120 })
    expect(setWidth).toHaveBeenCalledTimes(2)
  })
})
