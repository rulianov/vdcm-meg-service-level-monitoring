import { render, screen } from '@testing-library/react'
import { CalendarStrip } from './CalendarStrip'

describe('CalendarStrip', () => {
  it('labels a day with the weekday and the date, so that it fits a 46 px column, and keeps the month in the tooltip', () => {
    render(<CalendarStrip windows={[]} from={new Date('2026-11-19T00:00:00.000Z')} days={14} now={new Date('2026-11-19T10:00:00.000Z')} zone="utc" />)
    const strip = screen.getByTestId('calendar-strip')
    const first = strip.querySelector('[title="Thu 19 Nov"]')
    expect(first).toHaveTextContent(/^Thu 19$/)
    expect(strip.querySelectorAll('[title$="Nov"], [title$="Dec"]')).toHaveLength(14)
  })
})
