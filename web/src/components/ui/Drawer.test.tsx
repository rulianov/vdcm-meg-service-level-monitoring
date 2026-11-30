import { render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { Drawer } from './Drawer'

describe('Drawer', () => {
  it('renders a dialog named by its title with description and content', () => {
    render(
      <Drawer open onOpenChange={() => undefined} title="Incident 42" description="Input TS loss">
        <p>Body</p>
      </Drawer>,
    )
    const dialog = screen.getByRole('dialog', { name: 'Incident 42' })
    expect(dialog).toHaveAccessibleDescription('Input TS loss')
    expect(screen.getByText('Body')).toBeInTheDocument()
  })

  it('renders nothing when closed', () => {
    render(
      <Drawer open={false} onOpenChange={() => undefined} title="Incident 42">
        <p>Body</p>
      </Drawer>,
    )
    expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
  })

  it('closes with Escape', async () => {
    const onOpenChange = vi.fn()
    render(
      <Drawer open onOpenChange={onOpenChange} title="Incident 42">
        <p>Body</p>
      </Drawer>,
    )
    await userEvent.keyboard('{Escape}')
    expect(onOpenChange).toHaveBeenCalledWith(false)
  })

  it('closes with the labelled Close button', async () => {
    const onOpenChange = vi.fn()
    render(
      <Drawer open onOpenChange={onOpenChange} title="Incident 42">
        <p>Body</p>
      </Drawer>,
    )
    await userEvent.click(screen.getByRole('button', { name: 'Close' }))
    expect(onOpenChange).toHaveBeenCalledWith(false)
  })

  it('renders the footer', () => {
    render(
      <Drawer open onOpenChange={() => undefined} title="T" footer={<button>Acknowledge</button>}>
        x
      </Drawer>,
    )
    expect(screen.getByRole('button', { name: 'Acknowledge' })).toBeInTheDocument()
  })

  it('is 32 rem wide, capped at the viewport, unless a width is given', () => {
    render(
      <Drawer open onOpenChange={() => undefined} title="Default">
        x
      </Drawer>,
    )
    const dialog = screen.getByRole('dialog', { name: 'Default' })
    expect(dialog).toHaveClass('w-[min(32rem,100vw)]')
    expect(dialog.style.width).toBe('')
  })

  it('takes its width from the width prop, and then has no default width class to compete with it', () => {
    render(
      <Drawer open onOpenChange={() => undefined} title="Wide" width="54rem">
        x
      </Drawer>,
    )
    const dialog = screen.getByRole('dialog', { name: 'Wide' })
    expect(dialog.style.width).toBe('min(54rem, 100vw)')
    expect(dialog).not.toHaveClass('w-[min(32rem,100vw)]')
  })

  it('lets the caller put the focus where it wants after closing', async () => {
    const onCloseAutoFocus = vi.fn((e: Event) => { e.preventDefault() })
    const { rerender } = render(
      <Drawer open onOpenChange={() => undefined} title="T" onCloseAutoFocus={onCloseAutoFocus}>
        x
      </Drawer>,
    )
    rerender(
      <Drawer open={false} onOpenChange={() => undefined} title="T" onCloseAutoFocus={onCloseAutoFocus}>
        x
      </Drawer>,
    )
    await vi.waitFor(() => { expect(onCloseAutoFocus).toHaveBeenCalledTimes(1) })
  })
})
