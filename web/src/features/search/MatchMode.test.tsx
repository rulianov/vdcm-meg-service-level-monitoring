import { screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { alarmFixture, createFakeBackend, serviceFixture, vdcmFixture, type FakeOptions } from '@/test/fakeVdcmApi'
import { renderApp } from '@/test/renderApp'

/*
 * The text filter of the list pages matches a substring by default; two switches in the box turn on whole words and
 * regular expressions (lib/matchMode.ts). Case never matters.
 */

function mount(options: FakeOptions = {}, path = '/') {
  const backend = createFakeBackend({ role: 'viewer', vdcms: [vdcmFixture({ id: 'v1', name: 'MUX-Rack-1' })], ...options })
  const { router } = renderApp(path, backend)
  return { backend, router, user: userEvent.setup() }
}

const filterBox = (name: string) => screen.findByRole('searchbox', { name })
const alarmsSent = (b: ReturnType<typeof createFakeBackend>) => b.find('GET', /^\/alarms$/)

const alarms = [
  alarmFixture({ id: 'a1', name: 'Service Loss', subjectText: 'Board 1, Port 1, TS 233.31.1.8:50000, Service 1' }),
  alarmFixture({ id: 'a2', name: 'Events dropped', subjectText: 'nothing here' }),
  alarmFixture({ id: 'a3', name: 'Alerts', subjectText: 'x' }),
]

describe('whole word and regular expression in the top-bar filter', () => {
  it('a plain filter finds the text anywhere: "ts" is in "TS 233", "Events" and "Alerts"', async () => {
    const { user } = mount({ alarms }, '/alarms')
    await user.type(await filterBox('Filter alarms'), 'ts')
    expect(await screen.findByText('3 alarms')).toBeInTheDocument()
  })

  it('"Match whole words" keeps only the alarms that have the word, ignoring case, and puts it in the URL and the request', async () => {
    const { backend, router, user } = mount({ alarms }, '/alarms')
    await user.type(await filterBox('Filter alarms'), 'ts')
    expect(await screen.findByText('3 alarms')).toBeInTheDocument()

    const whole = screen.getByRole('button', { name: 'Match whole words' })
    expect(whole).toHaveAttribute('aria-pressed', 'false')
    await user.click(whole)
    await waitFor(() => { expect(router.state.location.search).toEqual({ q: 'ts', qWord: true }) })
    expect(await screen.findByText('1 alarms')).toBeInTheDocument()
    expect(screen.getByText('Service Loss')).toBeInTheDocument()
    expect(screen.queryByText('Events dropped')).not.toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Match whole words' })).toHaveAttribute('aria-pressed', 'true')
    expect(alarmsSent(backend).at(-1)?.query.get('qWord')).toBe('true')
    expect(alarmsSent(backend).at(-1)?.query.get('qRegex')).toBeNull()

    // Off again: back to a substring search.
    await user.click(screen.getByRole('button', { name: 'Match whole words' }))
    await waitFor(() => { expect(router.state.location.search).toEqual({ q: 'ts' }) })
    expect(await screen.findByText('3 alarms')).toBeInTheDocument()
  })

  it('"Use regular expression" reads the text as a pattern and takes over from whole words', async () => {
    const { backend, router, user } = mount({ alarms }, '/alarms?q=ts&qWord=true')
    expect(await screen.findByText('1 alarms')).toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'Use regular expression' }))
    await waitFor(() => { expect(router.state.location.search).toEqual({ q: 'ts', qRegex: true }) }) // no qWord any more
    expect(screen.getByRole('button', { name: 'Match whole words' })).toBeDisabled()
    expect(alarmsSent(backend).at(-1)?.query.get('qRegex')).toBe('true')

    const box = await filterBox('Filter alarms')
    await user.clear(box)
    await user.type(box, '^(events|alerts)')
    await waitFor(() => { expect(router.state.location.search).toMatchObject({ q: '^(events|alerts)', qRegex: true }) })
    // The fake searches the alarm text: the name comes first, so the pattern anchors on it.
    expect(await screen.findByText('2 alarms')).toBeInTheDocument()
    expect(screen.getByText('Alerts')).toBeInTheDocument()
    expect(screen.queryByText('Service Loss')).not.toBeInTheDocument()
  })

  it('a pattern that does not parse is not sent: the box says so and the list keeps its last good filter', async () => {
    const { backend, router, user } = mount({ alarms }, '/alarms?q=events&qRegex=true')
    const box = await filterBox('Filter alarms')
    expect(await screen.findByText('1 alarms')).toBeInTheDocument()
    const sent = alarmsSent(backend).length
    await user.clear(box)
    await user.type(box, '(ab')
    expect(await screen.findByText('Not a valid pattern')).toBeInTheDocument()
    expect(box).toHaveAttribute('aria-invalid', 'true')
    await new Promise((r) => setTimeout(r, 450)) // longer than the pause before a filter is applied
    expect(router.state.location.search).toEqual({ q: 'events', qRegex: true }) // the URL did not take the half pattern
    expect(alarmsSent(backend)).toHaveLength(sent)
    await user.type(box, ')') // now it is a pattern
    await waitFor(() => { expect(screen.queryByText('Not a valid pattern')).not.toBeInTheDocument() })
    await waitFor(() => { expect(router.state.location.search).toEqual({ q: '(ab)', qRegex: true }) })
  })

  it('a switch pressed in an empty box stays pressed for the text typed next', async () => {
    const { router, user } = mount({ alarms }, '/alarms')
    const box = await filterBox('Filter alarms')
    await user.click(screen.getByRole('button', { name: 'Match whole words' }))
    expect(screen.getByRole('button', { name: 'Match whole words' })).toHaveAttribute('aria-pressed', 'true')
    expect(router.state.location.search).toEqual({}) // nothing to filter by yet
    await user.type(box, 'ts')
    await waitFor(() => { expect(router.state.location.search).toEqual({ q: 'ts', qWord: true }) })
    expect(await screen.findByText('1 alarms')).toBeInTheDocument()
  })

  it('a link with the mode shows the switch pressed, and clearing the text removes both from the URL', async () => {
    const { router, user } = mount({ alarms }, '/alarms?q=ts&qWord=true')
    expect(await screen.findByRole('button', { name: 'Match whole words' })).toHaveAttribute('aria-pressed', 'true')
    await user.click(screen.getByRole('button', { name: 'Clear filter alarms' }))
    await waitFor(() => { expect(router.state.location.search).toEqual({}) })
  })

  it('the Incidents mode of the page reads them too', async () => {
    const { router } = mount({ alarms }, '/alarms?view=incidents&q=ts&qRegex=true')
    expect(await screen.findByRole('button', { name: 'Use regular expression' })).toHaveAttribute('aria-pressed', 'true')
    expect(router.state.location.search).toMatchObject({ view: 'incidents', q: 'ts', qRegex: true })
  })

  it('works on the Services page as well', async () => {
    const services = [serviceFixture({ id: 's1', name: 'Skiff Sports' }), serviceFixture({ id: 's2', name: 'RTX2' }), serviceFixture({ id: 's3', name: 'Skiff Sports News' })]
    const { router, user } = mount({ services }, '/services')
    await user.type(await filterBox('Filter services'), 'skiff sports')
    expect(await screen.findByText('2 channels')).toBeInTheDocument()
    await user.click(screen.getAllByRole('button', { name: 'Use regular expression' })[0] as HTMLElement)
    await waitFor(() => { expect(router.state.location.search).toEqual({ q: 'skiff sports', qRegex: true }) })
    await user.clear(await filterBox('Filter services'))
    await user.type(await filterBox('Filter services'), 'sports$')
    await waitFor(() => { expect(router.state.location.search).toMatchObject({ q: 'sports$' }) })
    expect(await screen.findByText('1 channels')).toBeInTheDocument()
    expect(screen.getByText('Skiff Sports')).toBeInTheDocument()
  })
})

describe('whole word and regular expression in the box on the page itself', () => {
  it('the Devices page box has the switches, and its filter reaches the list', async () => {
    const vdcms = [vdcmFixture({ id: 'v1', name: 'MUX-Rack-1' }), vdcmFixture({ id: 'v2', name: 'Rack-2' }), vdcmFixture({ id: 'v3', name: 'Trackside' })]
    const { router, user } = mount({ vdcms }, '/devices')
    const box = await screen.findByRole('searchbox', { name: 'Search devices' })
    const own = within(box.parentElement as HTMLElement)
    await user.type(box, 'rack{Enter}')
    await waitFor(() => { expect(router.state.location.search).toEqual({ q: 'rack' }) })
    expect(await screen.findByText('Trackside')).toBeInTheDocument() // a substring

    await user.click(own.getByRole('button', { name: 'Match whole words' }))
    await waitFor(() => { expect(router.state.location.search).toEqual({ q: 'rack', qWord: true }) })
    await waitFor(() => { expect(screen.queryByText('Trackside')).not.toBeInTheDocument() })
    expect(screen.getByText('MUX-Rack-1')).toBeInTheDocument()
    expect(screen.getByText('Rack-2')).toBeInTheDocument()
  })
})

// ---- the global search ("Search everywhere") -------------------------------------------------------------------------

import { render } from '@testing-library/react'
import { searchItem } from '@/test/fakeSearchApi'
import { Highlight } from './highlight'

const hits: NonNullable<FakeOptions['search']> = {
  items: {
    service: [
      searchItem({ id: 's1', title: 'MUX 1 Main', subtitle: 'CH-001', health: 'ALARM', serviceId: 's1' }),
      searchItem({ id: 's2', title: 'News HD', subtitle: 'muxfeed', matchedOn: 'channel ID', matched: 'muxfeed', health: 'OK', serviceId: 's2' }),
    ],
    vdcm: [searchItem({ id: 'v1', title: 'MUX-Rack-1', subtitle: '10.1.1.5', health: 'OK', vdcmId: 'v1' })],
    alarm: [searchItem({ id: 'al1', title: 'MUX buffer underflow', subtitle: 'board 3 · MUX-Rack-1', severity: 'major', vdcmId: 'v1' })],
  },
}
const globalBox = () => screen.findByRole('combobox', { name: /Search services/ })
const searchSent = (b: ReturnType<typeof createFakeBackend>) => b.find('GET', /^\/search$/)

describe('a name in quotes is exactly that alarm name', () => {
  const named = [
    alarmFixture({ id: 'n1', name: 'Service Loss' }),
    alarmFixture({ id: 'n2', name: 'Service loss at output' }),
    alarmFixture({ id: 'n3', name: 'TS Loss' }),
  ]

  it('says so in the box, and lists only the alarms of that name', async () => {
    const { backend, router, user } = mount({ alarms: named }, '/alarms')
    const box = await filterBox('Filter alarms')
    expect(box).toHaveAttribute('placeholder', expect.stringContaining('"exact name"'))
    expect(box).toHaveAttribute('title', expect.stringContaining('"Service Loss"'))

    await user.type(box, 'service loss')
    expect(await screen.findByText('2 alarms')).toBeInTheDocument() // words: both names contain them

    await user.clear(box)
    await user.type(box, '"service loss"')
    await waitFor(() => { expect(router.state.location.search).toEqual({ q: '"service loss"' }) })
    expect(await screen.findByText('1 alarms')).toBeInTheDocument()
    expect(screen.getByText('Service Loss')).toBeInTheDocument()
    expect(screen.queryByText('Service loss at output')).not.toBeInTheDocument()
    expect(alarmsSent(backend).at(-1)?.query.get('q')).toBe('"service loss"') // the server reads the quotes
  })

  it('the services list does not offer the quoted form', async () => {
    mount({ alarms: named, services: [serviceFixture({ id: 's1', name: 'Skiff Sports' })] }, '/services')
    expect(await filterBox('Filter services')).not.toHaveAttribute('title')
    expect((await filterBox('Filter services')).getAttribute('placeholder')).not.toContain('exact name')
  })
})

describe('whole word and regular expression in "Search everywhere"', () => {
  it('has the switches, sends the mode, and marks what the server says matched', async () => {
    const { backend, user } = mount({ search: hits })
    const box = await globalBox()
    await user.type(box, 'mux')
    await screen.findByRole('listbox', { name: 'Search results' })
    expect(screen.getByRole('option', { name: /News HD/ })).toBeInTheDocument() // a substring finds "muxfeed"

    await user.click(screen.getByRole('button', { name: 'Match whole words' }))
    await waitFor(() => { expect(searchSent(backend).at(-1)?.query.get('qWord')).toBe('true') })
    await waitFor(() => { expect(screen.queryByRole('option', { name: /News HD/ })).not.toBeInTheDocument() })
    const first = screen.getByRole('option', { name: /^MUX 1 Main/ })
    expect(first.querySelector('mark')).toHaveTextContent('MUX')
    expect(screen.getByText(/See all services matching “mux” as whole words/)).toBeInTheDocument()
  })

  it('a regular expression is asked for after a longer pause, and what it marks is what the server sent', async () => {
    const { backend, user } = mount({ search: hits })
    const box = await globalBox()
    await user.click(screen.getByRole('button', { name: 'Use regular expression' }))
    await user.type(box, '^mux \\d')
    expect(searchSent(backend)).toHaveLength(0) // the 400 ms pause has not passed
    const list = await screen.findByRole('listbox', { name: 'Search results' }, { timeout: 2000 })
    expect(searchSent(backend).at(-1)?.query.get('qRegex')).toBe('true')
    expect(within(list).getByRole('option', { name: /^MUX 1 Main/ }).querySelector('mark')).toHaveTextContent('MUX 1')
    expect(within(list).queryByRole('option', { name: /MUX-Rack-1/ })).not.toBeInTheDocument()
  })

  it('a pattern that does not parse is not sent; the popover says so', async () => {
    const { backend, user } = mount({ search: hits })
    await user.click(await screen.findByRole('button', { name: 'Use regular expression' }))
    const box = await globalBox()
    await user.type(box, '(ab')
    expect(await screen.findByText('Not a valid pattern.')).toBeInTheDocument()
    expect(box).toHaveAttribute('aria-invalid', 'true')
    await new Promise((r) => setTimeout(r, 600))
    expect(searchSent(backend)).toHaveLength(0)
  })

  it('a pattern the server refuses shows its reason, without Retry', async () => {
    const { user } = mount({ search: hits })
    await user.click(await screen.findByRole('button', { name: 'Use regular expression' }))
    await user.type(await globalBox(), '.*')
    expect(await screen.findByText(/matches every text/, undefined, { timeout: 2000 })).toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Retry' })).not.toBeInTheDocument()
  })

  it('"See all services" and Enter carry the mode to the Services list', async () => {
    const { router, user } = mount({ search: hits })
    await user.click(await screen.findByRole('button', { name: 'Match whole words' }))
    await user.type(await globalBox(), 'mux{Enter}')
    await waitFor(() => { expect(router.state.location.pathname).toBe('/services') })
    expect(router.state.location.search).toEqual({ q: 'mux', qWord: true })
  })

  it('the switches are the same in the filter and in "Search everywhere"', async () => {
    const { backend, router, user } = mount({ alarms, search: hits }, '/alarms')
    await filterBox('Filter alarms')
    await user.click(screen.getByRole('button', { name: 'Match whole words' }))
    await user.type(await filterBox('Filter alarms'), 'mux')
    await waitFor(() => { expect(router.state.location.search).toEqual({ q: 'mux', qWord: true }) })
    await user.click(screen.getByRole('button', { name: 'Search everywhere' }))
    expect(screen.getByRole('button', { name: 'Match whole words' })).toHaveAttribute('aria-pressed', 'true')
    await waitFor(() => { expect(searchSent(backend).at(-1)?.query.get('qWord')).toBe('true') })
  })
})

describe('Highlight with ranges from the server', () => {
  it('marks the ranges, in UTF-16 units, and nothing else', () => {
    // "Дом 🙂 ts": the emoji is two code units, so "ts" is at 7..9.
    const { container } = render(<Highlight text="Дом 🙂 ts" query="ignored" ranges={[[7, 9]]} />)
    expect(container.querySelectorAll('mark')).toHaveLength(1)
    expect(container.querySelector('mark')).toHaveTextContent('ts')
    expect(container).toHaveTextContent('Дом 🙂 ts')
  })

  it('an empty list marks nothing, even where the query text is', () => {
    const { container } = render(<Highlight text="events" query="ts" ranges={[]} />)
    expect(container.querySelector('mark')).toBeNull()
  })

  it('skips ranges that overlap or fall outside the text', () => {
    const { container } = render(<Highlight text="abcdef" query="" ranges={[[1, 3], [2, 4], [5, 99], [4, 4]]} />)
    expect([...container.querySelectorAll('mark')].map((m) => m.textContent)).toEqual(['bc'])
  })

  it('without ranges it marks the typed text, as before', () => {
    const { container } = render(<Highlight text="Events" query="ts" />)
    expect(container.querySelector('mark')).toHaveTextContent('ts')
  })
})
