import { etrCatalogue } from '@/test/fakeAlarmTimelineApi'
import { ALARM_SLOTS, alarmColour, alarmShape, alarmSlot, shapePath, SHAPES, shapeOfSlot } from './alarmColour'

describe('alarm colours', () => {
  it('gives every alarm of a group its own slot and its own shape', () => {
    for (const g of etrCatalogue()) {
      const slots = g.alarms.map((a) => alarmSlot(a.alarmId, a.name))
      expect(new Set(slots).size, g.key).toBe(slots.length)
      const shapes = g.alarms.map((a) => alarmShape(a.alarmId, a.name))
      expect(new Set(shapes).size, g.key).toBe(shapes.length)
    }
  })

  it('gives all the alarms the monitor knows of the three groups different slots', () => {
    const ids = [2, 3, 9, 34, 35, 55, 929, 933, 934, 800, 75, 32]
    const slots = ids.map((id) => alarmSlot(id, 'x'))
    expect(new Set(slots).size).toBe(ids.length)
    expect(Math.max(...slots)).toBeLessThanOrEqual(ALARM_SLOTS)
  })

  it('is the same for the same alarm wherever it is asked, as a token', () => {
    expect(alarmColour(55, 'TS Loss')).toBe(alarmColour(55, 'whatever the name says'))
    expect(alarmColour(55, 'TS Loss')).toMatch(/^var\(--alarm-\d+\)$/)
  })

  it('gives an unknown alarm a stable slot inside the palette, by id or by name', () => {
    expect(alarmSlot(4242, 'A')).toBe(alarmSlot(4242, 'B'))
    expect(alarmSlot(undefined, 'Odd')).toBe(alarmSlot(undefined, 'Odd'))
    for (const name of ['a', 'b', 'Odd', 'Something Else', '']) {
      const s = alarmSlot(undefined, name)
      expect(s).toBeGreaterThanOrEqual(1)
      expect(s).toBeLessThanOrEqual(ALARM_SLOTS)
    }
  })

  it('has a path for every shape and cycles the shapes over the slots', () => {
    for (const shape of SHAPES) expect(shapePath(shape, 10)).toMatch(/^M.*Z$/)
    expect(shapeOfSlot(1)).not.toBe(shapeOfSlot(2))
    expect(shapeOfSlot(1)).toBe(shapeOfSlot(1 + SHAPES.length))
  })
})
