import { Segmented } from "./Segmented";

/** The shared list pager: the caller's own count line, Prev/Next, and the
 *  page-size switch. `summary` is the caller's because a page measures a
 *  different thing (requests, infractions). */
export function Pager({
  summary,
  page,
  pageCount,
  pageSize,
  pageSizes,
  onPage,
  onPageSize,
  className,
}: {
  summary: string;
  page: number;
  pageCount: number;
  pageSize: number;
  pageSizes: readonly number[];
  onPage: (page: number) => void;
  onPageSize: (size: number) => void;
  className?: string;
}) {
  return (
    <div className={`flex flex-wrap items-center gap-x-4 gap-y-2 text-[11px] text-muted ${className ?? ""}`}>
      <span className="tabular-nums">{summary}</span>

      <div className="flex items-center gap-2">
        <button
          type="button"
          disabled={page <= 1}
          onClick={() => onPage(page - 1)}
          className="rounded-md border border-line bg-raised px-2 py-1 text-muted enabled:hover:text-ink disabled:opacity-40"
        >
          Prev
        </button>
        <span className="tabular-nums">
          page {page} / {pageCount}
        </span>
        <button
          type="button"
          disabled={page >= pageCount}
          onClick={() => onPage(page + 1)}
          className="rounded-md border border-line bg-raised px-2 py-1 text-muted enabled:hover:text-ink disabled:opacity-40"
        >
          Next
        </button>
      </div>

      <div className="ml-auto flex items-center gap-2">
        <span>Rows</span>
        <Segmented
          ariaLabel="Rows per page"
          value={String(pageSize)}
          onChange={(value) => onPageSize(Number(value))}
          options={pageSizes.map((size) => ({ value: String(size), label: String(size) }))}
        />
      </div>
    </div>
  );
}
