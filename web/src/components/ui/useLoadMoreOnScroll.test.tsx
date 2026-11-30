import { render, screen } from '@testing-library/react'
import { installIntersectionObserver } from '@/test/mockIntersectionObserver'
import { useLoadMoreOnScroll } from './useLoadMoreOnScroll'

afterEach(() => {
  vi.unstubAllGlobals()
})

interface HarnessProps {
  hasMore?: boolean
  loading?: boolean
  paused?: boolean
  itemCount?: number
  onLoadMore: () => void
  prefetchPx?: number
}

function Harness({ hasMore = true, loading = false, paused, itemCount = 100, onLoadMore, prefetchPx }: HarnessProps) {
  const watchEnd = useLoadMoreOnScroll({ hasMore, loading, ...(paused !== undefined && { paused }), itemCount, onLoadMore, ...(prefetchPx !== undefined && { prefetchPx }) })
  return (
    <div data-testid="scroller" style={{ overflowY: 'auto' }}>
      <div ref={watchEnd} data-testid="sentinel" />
    </div>
  )
}

describe('useLoadMoreOnScroll', () => {
  it('watches the sentinel inside the scroll container, one screen ahead of its end', () => {
    const io = installIntersectionObserver()
    render(<Harness onLoadMore={() => undefined} />)
    expect(io.live()).toHaveLength(1)
    const [observer] = io.live()
    expect(observer?.targets).toEqual([screen.getByTestId('sentinel')])
    expect(observer?.options?.root).toBe(screen.getByTestId('scroller'))
    expect(observer?.options?.rootMargin).toBe('0px 0px 400px 0px') // the test environment's scroll area is 400 px high
  })

  it('takes the prefetch distance from the caller', () => {
    const io = installIntersectionObserver()
    render(<Harness onLoadMore={() => undefined} prefetchPx={123} />)
    expect(io.live()[0]?.options?.rootMargin).toBe('0px 0px 123px 0px')
  })

  it('asks for the next page when the sentinel comes into view, once', () => {
    const io = installIntersectionObserver()
    const onLoadMore = vi.fn()
    render(<Harness onLoadMore={onLoadMore} />)
    io.intersect(false)
    expect(onLoadMore).not.toHaveBeenCalled()
    io.intersect(true)
    io.intersect(true) // a second report of the same sighting is not a second request
    expect(onLoadMore).toHaveBeenCalledTimes(1)
  })

  it('asks for nothing while a request runs, and looks again when it is done and the list grew', () => {
    const io = installIntersectionObserver()
    const onLoadMore = vi.fn()
    const { rerender } = render(<Harness onLoadMore={onLoadMore} loading />)
    expect(io.live()).toHaveLength(0)
    io.intersect(true)
    expect(onLoadMore).not.toHaveBeenCalled()

    rerender(<Harness onLoadMore={onLoadMore} itemCount={200} />)
    expect(io.live()).toHaveLength(1) // a new observer reports the state of a sentinel that did not move (a short list keeps filling)
    io.intersect(true)
    expect(onLoadMore).toHaveBeenCalledTimes(1)
    rerender(<Harness onLoadMore={onLoadMore} itemCount={200} loading />)
    expect(io.live()).toHaveLength(0)
  })

  it('stops when there is nothing more, when paused, and without IntersectionObserver', () => {
    const io = installIntersectionObserver()
    const onLoadMore = vi.fn()
    const { rerender } = render(<Harness onLoadMore={onLoadMore} hasMore={false} />)
    expect(io.live()).toHaveLength(0)
    rerender(<Harness onLoadMore={onLoadMore} paused />)
    expect(io.live()).toHaveLength(0)
    rerender(<Harness onLoadMore={onLoadMore} />)
    expect(io.live()).toHaveLength(1)
    rerender(<Harness onLoadMore={onLoadMore} paused />)
    expect(io.live()).toHaveLength(0) // the observer is released
    vi.unstubAllGlobals()
    expect(() => render(<Harness onLoadMore={onLoadMore} />)).not.toThrow()
  })
})
