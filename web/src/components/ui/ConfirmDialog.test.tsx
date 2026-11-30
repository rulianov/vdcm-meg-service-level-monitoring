import { render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { ConfirmDialog } from './ConfirmDialog'

function setup(onConfirm: () => void | Promise<void> = vi.fn()) {
  const onOpenChange = vi.fn()
  render(
    <ConfirmDialog
      open
      onOpenChange={onOpenChange}
      title="Enable northbound?"
      description="This changes alarm settings on vDCM-Source-01."
      confirmLabel="Enable"
      onConfirm={onConfirm}
    />,
  )
  return { onOpenChange, onConfirm }
}

describe('ConfirmDialog', () => {
  it('is an alertdialog with title and description', () => {
    setup()
    const dialog = screen.getByRole('alertdialog', { name: 'Enable northbound?' })
    expect(dialog).toHaveAccessibleDescription('This changes alarm settings on vDCM-Source-01.')
  })

  it('focuses Cancel first so Enter cannot confirm by accident', () => {
    setup()
    expect(screen.getByRole('button', { name: 'Cancel' })).toHaveFocus()
  })

  it('confirms, then closes', async () => {
    const onConfirm = vi.fn()
    const { onOpenChange } = setup(onConfirm)
    await userEvent.click(screen.getByRole('button', { name: 'Enable' }))
    await waitFor(() => { expect(onOpenChange).toHaveBeenCalledWith(false) })
    expect(onConfirm).toHaveBeenCalledTimes(1)
  })

  it('cancels without confirming', async () => {
    const onConfirm = vi.fn()
    const { onOpenChange } = setup(onConfirm)
    await userEvent.click(screen.getByRole('button', { name: 'Cancel' }))
    expect(onOpenChange).toHaveBeenCalledWith(false)
    expect(onConfirm).not.toHaveBeenCalled()
  })

  it('cancels with Escape', async () => {
    const { onOpenChange, onConfirm } = setup()
    await userEvent.keyboard('{Escape}')
    expect(onOpenChange).toHaveBeenCalledWith(false)
    expect(onConfirm).not.toHaveBeenCalled()
  })

  it('stays open and re-enables the buttons when onConfirm throws', async () => {
    const { onOpenChange } = setup(() => Promise.reject(new Error('boom')))
    await userEvent.click(screen.getByRole('button', { name: 'Enable' }))
    await waitFor(() => { expect(screen.getByRole('button', { name: 'Enable' })).toBeEnabled() })
    expect(onOpenChange).not.toHaveBeenCalled()
  })

  it('disables both buttons while an async confirm is pending', async () => {
    let resolve: () => void = () => undefined
    const pending = new Promise<void>((r) => { resolve = r })
    setup(() => pending)
    await userEvent.click(screen.getByRole('button', { name: 'Enable' }))
    expect(screen.getByRole('button', { name: 'Enable' })).toBeDisabled()
    expect(screen.getByRole('button', { name: 'Cancel' })).toBeDisabled()
    resolve()
    await waitFor(() => { expect(screen.getByRole('button', { name: 'Cancel' })).toBeEnabled() })
  })
})
