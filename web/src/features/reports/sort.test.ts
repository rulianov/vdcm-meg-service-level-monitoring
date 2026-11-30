import { sortRows } from './sort'

const rows = [
  { n: 'b', v: 0.99 },
  { n: 'a', v: null },
  { n: 'c', v: 0.5 },
  { n: 'd', v: 1 },
]
const value = (r: (typeof rows)[number], k: 'n' | 'v') => r[k]

describe('sortRows', () => {
  it('sorts numbers both ways and keeps missing values last', () => {
    expect(sortRows(rows, { key: 'v', dir: 'asc' }, value).map((r) => r.n)).toEqual(['c', 'b', 'd', 'a'])
    expect(sortRows(rows, { key: 'v', dir: 'desc' }, value).map((r) => r.n)).toEqual(['d', 'b', 'c', 'a'])
  })
  it('sorts text', () => {
    expect(sortRows(rows, { key: 'n', dir: 'asc' }, value).map((r) => r.n)).toEqual(['a', 'b', 'c', 'd'])
  })
  it('does not change its input', () => {
    const copy = [...rows]
    sortRows(rows, { key: 'v', dir: 'asc' }, value)
    expect(rows).toEqual(copy)
  })
})
