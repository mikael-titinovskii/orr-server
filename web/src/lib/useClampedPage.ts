/** Keeps the requested page inside the range the latest read reports. A page
 *  can fall out of range when rows disappear or a poll returns fewer matches;
 *  clamping it here lets the next read use the corrected offset. */
export function useClampedPage(page: number, total: number, pageSize: number, setPage: (page: number) => void) {
  const pageCount = Math.max(1, Math.ceil(total / pageSize));
  const current = Math.min(page, pageCount);
  if (current !== page) setPage(current);
  return { pageCount, current, start: (current - 1) * pageSize };
}
