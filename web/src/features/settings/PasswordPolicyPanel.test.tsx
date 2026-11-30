import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { simplePasswordPolicy } from '@/test/fakeAdminApi'
import { createFakeBackend, type FakeOptions } from '@/test/fakeVdcmApi'
import { renderApp } from '@/test/renderApp'

afterEach(() => {
  vi.unstubAllGlobals()
})

const WARNING = 'Weak passwords can be guessed quickly; keep the UI off the public internet.'
const PUT = /^\/settings\/password-policy$/

async function open(options: FakeOptions = { role: 'admin' }) {
  const backend = createFakeBackend(options)
  renderApp('/admin?tab=password-policy', backend)
  await screen.findByRole('form', { name: 'Password policy' })
  return backend
}

const number = (name: RegExp | string) => screen.getByRole('spinbutton', { name })
const check = (name: RegExp | string) => screen.getByRole('checkbox', { name })

describe('Password policy panel', () => {
  it('shows the current values, the defaults and no warning while the default applies', async () => {
    const backend = await open()
    expect(number('Minimum length')).toHaveValue(12)
    expect(number('Maximum length')).toHaveValue(256)
    expect(number('Classes to mix')).toHaveValue(3)
    expect(number('Classes not needed from length')).toHaveValue(20)
    expect(check('Common passwords')).toBeChecked()
    expect(check(/^A password that contains the user name/)).toBeChecked()
    expect(check(/^One character repeated/)).toBeChecked()
    expect(check('Require a digit')).not.toBeChecked()
    expect(screen.queryByText(WARNING)).not.toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Save password policy' })).toBeDisabled()
    expect(screen.getByRole('button', { name: 'Default' })).toBeDisabled() // nothing to reset
    expect(screen.getByText(/not applied to passwords that already exist/)).toBeInTheDocument()
    expect(screen.queryByText(/Changed/)).not.toBeInTheDocument() // nobody has changed it yet
    expect(backend.find('GET', /^\/settings\/password-policy$/)).toHaveLength(1)
  })

  it('labels every field and ties the hints to them', async () => {
    await open()
    for (const name of ['Minimum length', 'Maximum length', 'Classes to mix', 'Classes not needed from length']) {
      expect(number(name).getAttribute('aria-describedby')).toContain('-hint')
    }
    expect(screen.getByRole('group', { name: 'Classes that are always required' })).toBeInTheDocument()
    expect(screen.getAllByRole('checkbox')).toHaveLength(7)
  })

  it('saves an edit with the ETag it read, keeps the new values and says who changed it', async () => {
    const backend = await open()
    const user = userEvent.setup()
    await user.clear(number('Minimum length'))
    await user.type(number('Minimum length'), '6')
    await user.click(check('Require a digit'))
    await user.click(screen.getByRole('button', { name: 'Save password policy' }))
    await waitFor(() => { expect(backend.find('PUT', PUT)).toHaveLength(1) })
    const put = backend.find('PUT', PUT)[0]
    expect(put?.body).toMatchObject({ minLength: 6, requireDigit: true, maxLength: 256, rejectCommon: true })
    expect(put?.csrf).toBe('csrf-1')
    expect(await screen.findByText(/Password policy saved\. It applies to the next password that is set/)).toBeInTheDocument()
    expect(number('Minimum length')).toHaveValue(6)
    expect(check('Require a digit')).toBeChecked()
    expect(screen.getByRole('button', { name: 'Save password policy' })).toBeDisabled()
    expect(screen.getByText(/by alice/)).toBeInTheDocument()
    expect(backend.admin.policy.policy.minLength).toBe(6)
  })

  it('fills the form from the simple preset and saves it only when asked', async () => {
    const backend = await open()
    const user = userEvent.setup()
    await user.click(screen.getByRole('button', { name: 'Simple preset' }))
    expect(number('Minimum length')).toHaveValue(1)
    expect(number('Classes to mix')).toHaveValue(0)
    expect(number('Classes not needed from length')).toHaveValue(0)
    expect(check('Common passwords')).not.toBeChecked()
    expect(check(/^One character repeated/)).not.toBeChecked()
    expect(check(/^A password that contains the user name/)).toBeChecked()
    expect(screen.getByRole('button', { name: 'Simple preset' })).toBeDisabled()
    expect(backend.find('PUT', PUT)).toHaveLength(0) // a preset only fills the form
    await user.click(screen.getByRole('button', { name: 'Save password policy' }))
    await waitFor(() => { expect(backend.find('PUT', PUT)).toHaveLength(1) })
    expect(backend.find('PUT', PUT)[0]?.body).toEqual(simplePasswordPolicy())
    expect(await screen.findByText(/Password policy saved/)).toBeInTheDocument()
  })

  it('resets to the default and discards unsaved edits', async () => {
    const backend = await open({ role: 'admin', admin: { passwordPolicy: simplePasswordPolicy() } })
    const user = userEvent.setup()
    expect(number('Minimum length')).toHaveValue(1)
    expect(screen.getByText(/by erin/)).toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'Default' }))
    expect(number('Minimum length')).toHaveValue(12)
    expect(check('Common passwords')).toBeChecked()
    await user.click(screen.getByRole('button', { name: 'Discard changes' }))
    expect(number('Minimum length')).toHaveValue(1) // back to what is stored
    await user.click(screen.getByRole('button', { name: 'Default' }))
    await user.click(screen.getByRole('button', { name: 'Save password policy' }))
    await waitFor(() => { expect(backend.find('PUT', PUT)).toHaveLength(1) })
    expect(backend.find('PUT', PUT)[0]?.body).toMatchObject({ minLength: 12, minClasses: 3, skipClassesFrom: 20, rejectCommon: true })
    await waitFor(() => { expect(screen.queryByText(WARNING)).not.toBeInTheDocument() })
  })

  it('explains a conflict, shows what is stored now, and lets the administrator save again', async () => {
    const backend = await open()
    const user = userEvent.setup()
    await user.clear(number('Minimum length'))
    await user.type(number('Minimum length'), '9')
    // Another administrator saves first.
    backend.admin.policy.policy = { ...backend.admin.policy.policy, minLength: 14 }
    backend.admin.policy.version += 1
    await user.click(screen.getByRole('button', { name: 'Save password policy' }))
    expect(await screen.findByRole('alert')).toHaveTextContent('Someone else changed the password policy while you were editing')
    await waitFor(() => { expect(number('Minimum length')).toHaveValue(14) }) // the current value, not the lost edit
    expect(backend.admin.policy.policy.minLength).toBe(14)
    await user.clear(number('Minimum length'))
    await user.type(number('Minimum length'), '9')
    await user.click(screen.getByRole('button', { name: 'Save password policy' }))
    await waitFor(() => { expect(backend.admin.policy.policy.minLength).toBe(9) })
    await waitFor(() => { expect(screen.queryByRole('alert')).not.toBeInTheDocument() })
  })

  it('shows the server’s reason under the field that was refused', async () => {
    const user = userEvent.setup()
    await open()
    await user.clear(number('Minimum length'))
    await user.type(number('Minimum length'), '0')
    await user.click(screen.getByRole('button', { name: 'Save password policy' }))
    const message = await screen.findByText('between 1 and 128 characters')
    expect(number('Minimum length')).toHaveAttribute('aria-invalid', 'true')
    expect(number('Minimum length').getAttribute('aria-describedby')).toContain(message.id)
  })

  it('cannot save while a number is empty', async () => {
    const user = userEvent.setup()
    const backend = await open()
    await user.clear(number('Minimum length'))
    expect(screen.getByRole('button', { name: 'Save password policy' })).toBeDisabled()
    expect(backend.find('PUT', PUT)).toHaveLength(0)
  })

  describe('the warning about a weak policy', () => {
    it('appears for a minimum under 8 characters, with the reason, and does not block the save', async () => {
      const backend = await open()
      const user = userEvent.setup()
      await user.clear(number('Minimum length'))
      await user.type(number('Minimum length'), '4')
      expect(screen.getByText(WARNING)).toBeInTheDocument()
      expect(screen.getByText('The minimum length is 4 characters, below 8.')).toBeInTheDocument()
      expect(screen.queryByText('Common passwords are allowed.')).not.toBeInTheDocument()
      const save = screen.getByRole('button', { name: 'Save password policy' })
      expect(save).toBeEnabled()
      await user.click(save)
      await waitFor(() => { expect(backend.find('PUT', PUT)).toHaveLength(1) })
      expect(await screen.findByText(/Password policy saved/)).toBeInTheDocument()
      expect(screen.getByText(WARNING)).toBeInTheDocument() // stays while the stored policy is weak
    })

    it('appears when common passwords are allowed and goes when they are refused again', async () => {
      const user = userEvent.setup()
      await open()
      await user.click(check('Common passwords'))
      expect(screen.getByText(WARNING)).toBeInTheDocument()
      expect(screen.getByText('Common passwords are allowed.')).toBeInTheDocument()
      await user.click(check('Common passwords'))
      expect(screen.queryByText(WARNING)).not.toBeInTheDocument()
    })

    it('names both reasons for the simple preset', async () => {
      await open({ role: 'admin', admin: { passwordPolicy: simplePasswordPolicy() } })
      const note = screen.getByRole('note')
      expect(within(note).getByText(WARNING)).toBeInTheDocument()
      expect(within(note).getAllByRole('listitem')).toHaveLength(2)
    })
  })

  it('is read-only for an engineer: the values show, nothing can be changed or saved', async () => {
    const backend = await open({ role: 'engineer', admin: { passwordPolicy: simplePasswordPolicy() } })
    expect(number('Minimum length')).toHaveValue(1)
    expect(number('Minimum length')).toBeDisabled()
    expect(check('Common passwords')).toBeDisabled()
    expect(screen.getByText('An administrator can change the password policy.')).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Save password policy' })).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Simple preset' })).not.toBeInTheDocument()
    expect(screen.getByText(WARNING)).toBeInTheDocument() // the engineer is told it is weak too
    expect(backend.find('PUT', PUT)).toHaveLength(0)
  })

  it.each(['viewer', 'operator'] as const)('is out of reach of a %s: the router sends them away and nothing is requested', async (role) => {
    const backend = createFakeBackend({ role })
    const { router } = renderApp('/admin?tab=password-policy', backend)
    await waitFor(() => { expect(router.state.location.pathname).toBe('/') })
    expect(screen.queryByRole('tab', { name: 'Password policy' })).not.toBeInTheDocument()
    expect(backend.requests.some((r) => r.path === '/settings/password-policy')).toBe(false)
  })

  it.each(['engineer', 'admin'] as const)('is offered to an %s as a tab of the Admin area', async (role) => {
    renderApp('/admin', createFakeBackend({ role }))
    expect(await screen.findByRole('tab', { name: 'Password policy' })).toBeInTheDocument()
  })

  it('says so when the policy cannot be read and offers a retry', async () => {
    const backend = createFakeBackend({ role: 'admin', admin: { passwordPolicyStatus: 500 } })
    renderApp('/admin?tab=password-policy', backend)
    expect(await screen.findByRole('button', { name: 'Retry' })).toBeInTheDocument()
  })
})
