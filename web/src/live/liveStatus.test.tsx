import { act, renderHook } from '@testing-library/react'
import { setLiveStatus, useLiveStatus } from './liveStatus'

afterEach(() => { setLiveStatus('polling') })

describe('liveStatus', () => {
  it('starts as polling because no feed is connected yet', () => {
    const { result } = renderHook(() => useLiveStatus())
    expect(result.current).toBe('polling')
  })

  it('notifies subscribers when the feed client changes it', () => {
    const { result } = renderHook(() => useLiveStatus())
    act(() => { setLiveStatus('live') })
    expect(result.current).toBe('live')
    act(() => { setLiveStatus('reconnecting') })
    expect(result.current).toBe('reconnecting')
  })
})
