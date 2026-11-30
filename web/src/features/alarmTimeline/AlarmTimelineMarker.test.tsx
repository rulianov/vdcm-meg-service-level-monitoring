import { render, screen, within } from '@testing-library/react'
import type { ComponentProps } from 'react'
import { publishCursor } from '@/features/metrics/sharedCursor'
import { intervalFixture } from '@/test/fakeAlarmTimelineApi'
import { act } from '@testing-library/react'
import { AlarmTimeline } from './AlarmTimeline'
import { buildLanes } from './model'

const WIN = { from: 1000, to: 2000 }

const lanesOf = (...patches: Parameters<typeof intervalFixture>[0][]) => buildLanes(patches.map(intervalFixture))
const lanes = () =>
  lanesOf(
    { alarmId: 'cc', name: 'CC Error', identity: 'cc-id', start: 1250, end: 1500 },
    { alarmId: 'pts', name: 'PTS Error', identity: 'pts-id', start: 1600, end: 1700 },
  )
const base = (patch: Partial<ComponentProps<typeof AlarmTimeline>> = {}): ComponentProps<typeof AlarmTimeline> => ({
  title: 'Alarm timeline',
  lanes: lanes(),
  window: WIN,
  now: 1900,
  zone: 'utc',
  ...patch,
})
const show = (patch: Partial<ComponentProps<typeof AlarmTimeline>> = {}) => render(<AlarmTimeline {...base(patch)} />)
const barOf = (id: string) => document.querySelector<SVGGElement>(`g[data-alarm-id="${id}"]`) as SVGGElement

describe('AlarmTimeline: the alarm marker', () => {
  it('draws a dashed line at the instant with the word "alarm" above the plot', () => {
    show({ marker: { at: 1500 } })
    const line = screen.getByTestId('alarm-marker')
    expect(line.style.left).toBe('50%')
    expect(line).toHaveAttribute('title', 'alarm 1970-01-01 00:25:00 UTC')
    expect(screen.getByTestId('alarm-marker-head')).toHaveTextContent('alarm')
    expect(screen.getByTestId('timeline-caption')).toHaveTextContent('the dashed line marked "alarm"')
  })

  it('outlines the bar of the alarm and its lane, and says so in words; the other alarm is left alone', () => {
    show({ marker: { at: 1250, alarmId: 'cc' } })
    expect(barOf('cc')).toHaveAttribute('data-marked', 'true')
    expect(barOf('cc').querySelector('[data-marked-outline]')).not.toBeNull()
    expect(barOf('cc').getAttribute('aria-label')).toMatch(/, the alarm you jumped here from$/)
    expect(barOf('pts')).not.toHaveAttribute('data-marked')
    expect(barOf('pts').querySelector('[data-marked-outline]')).toBeNull()
    const lanesMarked = Array.from(document.querySelectorAll('[data-lane-label] [data-marked]'))
    expect(lanesMarked).toHaveLength(1)
    expect(lanesMarked[0]).toHaveTextContent('Holds the alarm you jumped here from.')
    expect(lanesMarked[0]).toHaveTextContent('CC Error')
    expect(document.querySelectorAll('[data-marked-band]')).toHaveLength(1)
  })

  it('draws only the line when the alarm is not among the lanes', () => {
    show({ marker: { at: 1250, alarmId: 'gone' } })
    expect(screen.getByTestId('alarm-marker')).toBeInTheDocument()
    expect(document.querySelector('[data-marked]')).toBeNull()
  })

  it('draws nothing for a marker outside the window or none', () => {
    show({ marker: { at: 9000, alarmId: 'cc' } })
    expect(screen.queryByTestId('alarm-marker')).not.toBeInTheDocument()
    expect(screen.getByTestId('timeline-caption')).not.toHaveTextContent('alarm you jumped')
    // The bar is still outlined: the reader may have moved the window, the alarm is the one they came for.
    expect(barOf('cc')).toHaveAttribute('data-marked', 'true')
  })

  it('does not take the pointer: the shared cursor still draws over it', () => {
    show({ marker: { at: 1500 }, syncKey: 'k' })
    act(() => { publishCursor('k', 1100, 'chart') })
    expect(screen.getByTestId('timeline-cursor')).toBeInTheDocument()
    expect(screen.getByTestId('alarm-marker')).toHaveClass('pointer-events-none')
    expect(within(screen.getByTestId('alarm-timeline')).getAllByTestId('alarm-marker')).toHaveLength(1)
  })

  it('looks as before without a marker', () => {
    show()
    expect(screen.queryByTestId('alarm-marker')).not.toBeInTheDocument()
    expect(document.querySelector('[data-marked]')).toBeNull()
  })
})
