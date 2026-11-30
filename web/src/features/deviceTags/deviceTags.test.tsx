import { QueryClientProvider } from '@tanstack/react-query'
import { render, screen, waitFor, within } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { RouterProvider, createMemoryHistory, createRootRoute, createRouter } from '@tanstack/react-router'
import type { ReactNode } from 'react'
import { createQueryClient } from '@/api/queryClient'
import { DeviceTagChips, OutsideFilterBanner, TAG_COUNT_NOTE, tagEmpty, scopeSuffix, useTagFilter } from '.'

async function at(path: string, children: ReactNode) {
  const root = createRootRoute({ component: () => <>{children}</> })
  const router = createRouter({ routeTree: root, history: createMemoryHistory({ initialEntries: [path] }) })
  render(
    <QueryClientProvider client={createQueryClient(() => undefined)}>
      <RouterProvider router={router} />
    </QueryClientProvider>,
  )
  await waitFor(() => { expect(router.state.status).toBe('idle') })
  return router
}

const tagsOf = (router: { state: { location: { search: unknown } } }) => (router.state.location.search as { tags?: string }).tags

describe('OutsideFilterBanner', () => {
  it('names the object and its tags, per kind', async () => {
    await at('/x?tags=Dallas', (
      <>
        <OutsideFilterBanner what="service" deviceTags={['Austin']} />
        <OutsideFilterBanner what="alarm" deviceTags={['Austin']} />
        <OutsideFilterBanner what="incident" deviceTags={['Austin', 'Houston']} />
      </>
    ))
    expect(await screen.findByText("This service's devices are tagged Austin, outside your filter (Dallas).")).toBeInTheDocument()
    expect(screen.getByText("This alarm's device is tagged Austin, outside your filter (Dallas).")).toBeInTheDocument()
    expect(screen.getByText("This incident's devices are tagged Austin + Houston, outside your filter (Dallas).")).toBeInTheDocument()
  })

  it('offers to add each tag to the filter, and to show all devices', async () => {
    const user = userEvent.setup()
    const router = await at('/x?tags=Dallas', <OutsideFilterBanner what="incident" deviceTags={['Austin', 'Houston']} />)
    await user.click(await screen.findByRole('button', { name: 'Add Houston to filter' }))
    await waitFor(() => { expect(tagsOf(router)).toBe('Dallas,Houston') })
    await waitFor(() => { expect(screen.queryByText(/outside your filter/)).not.toBeInTheDocument() }) // Houston is in the filter now
  })

  it('Show all devices clears the filter', async () => {
    const user = userEvent.setup()
    const router = await at('/x?tags=Dallas,Lab', <OutsideFilterBanner what="service" deviceTags={['Austin']} />)
    expect(await screen.findByText(/outside your filter \(Dallas, Lab\)/)).toBeInTheDocument()
    await user.click(screen.getByRole('button', { name: 'Show all devices' }))
    await waitFor(() => { expect(tagsOf(router)).toBeUndefined() })
  })

  it.each([
    ['inside the filter', '/x?tags=Dallas', ['Austin', 'dallas']],
    ['no filter', '/x', ['Austin']],
    ['no tags', '/x?tags=Dallas', []],
    ['not loaded', '/x?tags=Dallas', undefined],
    ['Devices pages', '/devices/a?tags=Dallas', ['Austin']],
  ])('shows nothing: %s', async (_name, path, deviceTags) => {
    await at(path, <><OutsideFilterBanner what="service" deviceTags={deviceTags} /><p>page</p></>)
    await screen.findByText('page')
    expect(screen.queryByText(/outside your filter/)).not.toBeInTheDocument()
  })

  it('reads Untagged as outside for something that has tags', async () => {
    await at('/x?tags=none', <OutsideFilterBanner what="service" deviceTags={['Austin']} />)
    expect(await screen.findByText("This service's devices are tagged Austin, outside your filter (Untagged).")).toBeInTheDocument()
  })
})

describe('DeviceTagChips', () => {
  it('shows the tags, or nothing, or a dash', () => {
    render(
      <>
        <DeviceTagChips tags={['Austin', 'Dallas']} />
        <DeviceTagChips tags={[]} dash />
        <DeviceTagChips tags={undefined} />
      </>,
    )
    expect(screen.getByText('Austin')).toBeInTheDocument()
    expect(screen.getByText('Dallas')).toBeInTheDocument()
    expect(screen.getByText('–')).toBeInTheDocument()
  })

  it('caps at three and counts the rest, whose tooltip lists them', () => {
    render(<DeviceTagChips tags={['a', 'b', 'c', 'd', 'e']} />)
    expect(screen.queryByText('d')).not.toBeInTheDocument()
    const more = screen.getByText('+2')
    expect(more).toHaveAttribute('title', 'd, e')
    expect(more.parentElement).toHaveAttribute('title', 'Tags: a, b, c, d, e')
  })

  it('wraps by default, but stays on one line in a table cell with oneLine (a wrapped chip row overlaps the rows around it)', () => {
    const long = 'pylon-headend-with-a-very-long-tag-name'
    render(
      <>
        <span data-testid="wrapped">
          <DeviceTagChips tags={[long, 'b', 'c', 'd']} />
        </span>
        <span data-testid="one-line">
          <DeviceTagChips tags={[long, 'b', 'c', 'd']} oneLine />
        </span>
      </>,
    )
    const wrapped = screen.getByTestId('wrapped').firstElementChild as HTMLElement
    const oneLine = screen.getByTestId('one-line').firstElementChild as HTMLElement
    expect(wrapped).toHaveClass('flex-wrap')
    expect(oneLine).toHaveClass('flex-nowrap', 'min-w-0')
    expect(oneLine).not.toHaveClass('flex-wrap')
    // A long tag may shrink and is cut with an ellipsis; "+N" never shrinks, so the count stays visible.
    const chips = Array.from(oneLine.children) as HTMLElement[]
    expect(chips[0]).toHaveClass('shrink', 'min-w-0')
    expect(chips[0]?.firstElementChild).toHaveClass('truncate')
    expect(screen.getAllByText('+1').at(-1)).toHaveClass('shrink-0')
    expect(oneLine).toHaveAttribute('title', `Tags: ${long}, b, c, d`)
  })

  it('explains that counts per tag can add up to more than the total', () => {
    expect(TAG_COUNT_NOTE).toContain('add up to more than the total')
  })
})

describe('wording', () => {
  function Probe() {
    const filter = useTagFilter()
    const empty = tagEmpty(filter, { title: 'No open alarms', description: 'plain' }, 'No open alarms', 'filtered text')
    return (
      <div>
        <p data-testid="suffix">{scopeSuffix(filter)}</p>
        <h2>{empty.title}</h2>
        <p>{empty.description}</p>
        {empty.action}
      </div>
    )
  }

  it('names the tag after "for" and offers the way out', async () => {
    await at('/alarms?tags=Lab', <Probe />)
    expect(await screen.findByRole('heading', { name: 'No open alarms for tag Lab' })).toBeInTheDocument()
    expect(screen.getByText('filtered text')).toBeInTheDocument()
    expect(screen.getByTestId('suffix')).toHaveTextContent('for tag Lab')
    expect(screen.getByRole('button', { name: 'Show all devices' })).toBeInTheDocument()
  })

  it('says "tags" for several, with at most two names and then +N', async () => {
    await at('/alarms?tags=Lab,Dallas,Austin', <Probe />)
    expect(await screen.findByRole('heading', { name: 'No open alarms for tags Lab, Dallas +1' })).toBeInTheDocument()
  })

  it('says "untagged devices" for Untagged alone', async () => {
    await at('/alarms?tags=none', <Probe />)
    expect(await screen.findByRole('heading', { name: 'No open alarms for untagged devices' })).toBeInTheDocument()
  })

  it('is the plain text without tags, and on Devices', async () => {
    await at('/alarms', <Probe />)
    expect(await screen.findByRole('heading', { name: 'No open alarms' })).toBeInTheDocument()
    expect(screen.getByText('plain')).toBeInTheDocument()
    expect(screen.queryByRole('button')).not.toBeInTheDocument()
    expect(within(screen.getByTestId('suffix')).queryByText(/./)).toBeNull()
  })
})
