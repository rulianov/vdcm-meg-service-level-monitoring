import '@/test/xyflow'
import { screen, waitFor, within } from '@testing-library/react'
import type { ServicePath } from '@/api/path'
import { createFakeBackend } from '@/test/fakeVdcmApi'
import { goldenPath } from '@/test/pathFixtures'
import { preferPathView } from '@/test/pathView'
import { labFleet } from '@/test/readFixtures'
import { renderApp } from '@/test/renderApp'

/*
 * an internal note that is not part of this repository section 9, drawn: SRT and HTTP loopbacks on the Path tab (synthetic goldens of
 * internal/path/loopback_protocols_test.go). The members of the SRT input carry a stream ID; the page must never show it.
 */

afterEach(() => {
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

async function openFlow(path: ServicePath) {
  renderApp('/services/s1?tab=path', createFakeBackend({ ...labFleet(), path: { paths: { s1: path } } }))
  await screen.findByRole('group', { name: 'Service path flow' }, { timeout: 5000 })
  await waitFor(() => { expect(document.querySelector('[data-flow-node]')).not.toBeNull() }, { timeout: 5000 })
}

async function openTable(path: ServicePath) {
  preferPathView('table')
  renderApp('/services/s1?tab=path', createFakeBackend({ ...labFleet(), path: { paths: { s1: path } } }))
  await screen.findByRole('group', { name: 'Service path diagram' }, { timeout: 5000 })
  await waitFor(() => { expect(document.querySelector('[data-hop]')).not.toBeNull() }, { timeout: 5000 })
}

const noStreamID = () => {
  expect(document.body.innerHTML).not.toContain('sid-secret')
  for (const el of document.querySelectorAll('[title], [aria-label]')) {
    expect(`${el.getAttribute('title') ?? ''} ${el.getAttribute('aria-label') ?? ''}`).not.toContain('sid-secret')
  }
}

describe('an SRT loopback on the Path tab', () => {
  it('the output end: one mark, the note says the address, and links the service of the caller input', async () => {
    await openFlow(goldenPath('checked_loopback_srt_chain', 's1'))
    expect(document.querySelectorAll('[data-pill="loopback"]')).toHaveLength(1)
    const note = screen.getByTestId('loopback-note')
    expect(note).toHaveTextContent(
      'Transcoder sends SRT listener :34003 and also takes it back in on its own input SRT caller :20001 over SRT 192.0.2.27:34003, for the service News 24 return.',
    )
    expect(within(note).getByRole('link', { name: 'Open the service News 24 return' })).toHaveAttribute('href', '/services/svc-return')
    noStreamID()
  })

  it('the input end: the caller input is marked and the page holds no stream ID, also with Path as text open', async () => {
    await openFlow(goldenPath('checked_loopback_srt_return', 's1'))
    expect(document.querySelectorAll('[data-pill="loopback"]')).toHaveLength(1)
    expect(screen.getByTestId('loopback-note')).toHaveTextContent('where this path starts, from the service News 24.')
    screen.getByRole('button', { name: 'Path as text' }).click()
    await waitFor(() => { expect(screen.getByText(/Looped back: this input takes back Transcoder's own output/)).toBeVisible() })
    noStreamID()
  })
})

describe('an HTTP loopback through the server a packager publishes to', () => {
  it('flow: the packager carries the mark and the note names the server', async () => {
    await openFlow(goldenPath('checked_loopback_abr_packager', 's1'))
    expect(document.querySelectorAll('[data-pill="loopback"]').length).toBeGreaterThanOrEqual(1)
    expect(screen.getByTestId('loopback-note')).toHaveTextContent(
      'Transcoder publishes with packager origin and also pulls it back in on its own input HLS :20002 through the server at https://cdn.example.net/hls/news24.m3u8',
    )
  })

  it('table: the packager row carries the mark', async () => {
    await openTable(goldenPath('checked_loopback_abr_packager', 's1'))
    const marks = [...document.querySelectorAll('[data-loopback=""]')]
    expect(marks).toHaveLength(1)
    expect(marks[0]?.closest('[data-row-id]')?.getAttribute('data-row-kind')).toBe('packager')
    expect(marks[0]).toHaveTextContent('through the server at https://cdn.example.net/hls/news24.m3u8')
  })
})
