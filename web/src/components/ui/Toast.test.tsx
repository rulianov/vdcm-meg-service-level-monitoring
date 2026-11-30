import { act, render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { ToastProvider, useToast } from './Toast'

function Buttons() {
  const toast = useToast()
  return (
    <>
      <button onClick={() => { toast.success('Saved.') }}>ok</button>
      <button onClick={() => { toast.error('Failed.') }}>fail</button>
    </>
  )
}

describe('Toast', () => {
  it('announces success politely and errors as alerts', async () => {
    const user = userEvent.setup()
    render(<ToastProvider><Buttons /></ToastProvider>)
    await user.click(screen.getByRole('button', { name: 'ok' }))
    expect(screen.getByRole('status')).toHaveTextContent('Saved.')
    await user.click(screen.getByRole('button', { name: 'fail' }))
    expect(screen.getByRole('alert')).toHaveTextContent('Failed.')
  })

  it('can be dismissed and disappears by itself', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    try {
      const user = userEvent.setup({ advanceTimers: vi.advanceTimersByTime })
      render(<ToastProvider><Buttons /></ToastProvider>)
      await user.click(screen.getByRole('button', { name: 'ok' }))
      await user.click(screen.getByRole('button', { name: 'Dismiss notification' }))
      expect(screen.queryByRole('status')).not.toBeInTheDocument()
      await user.click(screen.getByRole('button', { name: 'ok' }))
      act(() => { vi.advanceTimersByTime(6_100) })
      expect(screen.queryByRole('status')).not.toBeInTheDocument()
    } finally {
      vi.useRealTimers()
    }
  })

  it('throws outside a provider', () => {
    const spy = vi.spyOn(console, 'error').mockImplementation(() => undefined)
    expect(() => render(<Buttons />)).toThrow(/ToastProvider/)
    spy.mockRestore()
  })
})
