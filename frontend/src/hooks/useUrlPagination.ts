import { useCallback } from 'react';
import { useSearchParams } from 'react-router-dom';
import { DEFAULT_PAGE_SIZE, PAGE_SIZE_OPTIONS } from '@code/common';

export interface UseUrlPaginationOptions {
  defaultPageSize?: number;
  pageKey?: string;
  pageSizeKey?: string;
}

const VALID_PAGE_SIZES = new Set(PAGE_SIZE_OPTIONS);

/**
 * 基于宿主页本地 react-router-dom 的 URL 双向同步分页 Hook，
 * 避免跨工作区 symlink 包调用 react-router-dom 导致多份 React Context 实例冲突。
 */
export function useUrlPagination(options: UseUrlPaginationOptions = {}) {
  const {
    defaultPageSize = DEFAULT_PAGE_SIZE,
    pageKey = 'page',
    pageSizeKey = 'pageSize',
  } = options;

  const [searchParams, setSearchParams] = useSearchParams();

  const rawPage = parseInt(searchParams.get(pageKey) || '1', 10);
  const page = Number.isFinite(rawPage) && rawPage > 0 ? rawPage : 1;

  const rawPageSize = parseInt(
    searchParams.get(pageSizeKey) || String(defaultPageSize),
    10
  );
  const pageSize =
    Number.isFinite(rawPageSize) && VALID_PAGE_SIZES.has(rawPageSize)
      ? rawPageSize
      : defaultPageSize;

  const setPage = useCallback(
    (nextPage: number) => {
      const target = Math.max(1, nextPage);
      setSearchParams((prev) => {
        const next = new URLSearchParams(prev);
        next.set(pageKey, String(target));
        return next;
      });
    },
    [pageKey, setSearchParams]
  );

  const setPageSize = useCallback(
    (nextPageSize: number) => {
      setSearchParams((prev) => {
        const next = new URLSearchParams(prev);
        next.set(pageSizeKey, String(nextPageSize));
        next.set(pageKey, '1');
        return next;
      });
    },
    [pageKey, pageSizeKey, setSearchParams]
  );

  const resetPage = useCallback(() => {
    setPage(1);
  }, [setPage]);

  return {
    page,
    pageSize,
    setPage,
    setPageSize,
    resetPage,
  };
}

export default useUrlPagination;
