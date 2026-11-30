import { useQueryClient, type InfiniteData, type QueryKey } from '@tanstack/react-query'
import { MAX_POLLED_PAGES } from '@/api/readApi'
import { useLoadMoreOnScroll } from './useLoadMoreOnScroll'

/** Rows loaded automatically while scrolling. Beyond this the list stops by itself and the Load more button asks for each page, so a very long history cannot fill the memory of the tab. */
export const AUTO_LOAD_MAX_ROWS = 10_000

interface InfiniteList {
  data: InfiniteData<unknown> | undefined
  hasNextPage: boolean
  isFetching: boolean
  isFetchingNextPage: boolean
  isFetchNextPageError: boolean
  isPlaceholderData: boolean
  fetchNextPage: () => Promise<unknown>
  refetch: () => Promise<unknown>
}

/**
 * Everything a list that loads more rows while it is scrolled needs, for a TanStack infinite query: the sentinel to
 * put at the end of the scroll area and the props of `LoadMoreFooter`.
 */
export function useLoadMoreList(list: InfiniteList, queryKey: QueryKey, itemCount: number, noun: string) {
  const queryClient = useQueryClient()
  const auto = itemCount < AUTO_LOAD_MAX_ROWS && !list.isFetchNextPageError
  const watchEnd = useLoadMoreOnScroll({
    hasMore: list.hasNextPage,
    // A refresh or a filter change in flight: the pages on screen are about to be replaced.
    loading: list.isFetching || list.isPlaceholderData,
    paused: !auto,
    itemCount,
    onLoadMore: () => void list.fetchNextPage(),
  })
  const deep = (list.data?.pages.length ?? 0) > MAX_POLLED_PAGES
  const footer = {
    noun,
    hasMore: list.hasNextPage,
    loading: list.isFetchingNextPage,
    failed: list.isFetchNextPageError,
    auto,
    onLoadMore: () => void list.fetchNextPage(),
    ...(deep && {
      onReload: () => {
        // Back to the first page: a refresh of the whole list would reload every page it holds.
        queryClient.setQueryData<InfiniteData<unknown>>(queryKey, (d) => d && { pages: d.pages.slice(0, 1), pageParams: d.pageParams.slice(0, 1) })
        void list.refetch()
      },
    }),
  }
  return { watchEnd, footer }
}
