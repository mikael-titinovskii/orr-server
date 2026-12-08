import { useCallback, useMemo, useState } from "react";
import { Pager } from "../../components/Pager";
import { ResourceView } from "../../components/ResourceView";
import { useKeys } from "../../state/app";
import { fetchLog } from "../../api/client";
import { useApi } from "../../api/useApi";
import { useDebounced } from "../../lib/useDebounced";
import { useClampedPage } from "../../lib/useClampedPage";
import { ALL_KEYS, keyDisplay, type LogPage } from "../../api/types";
import { keyColor, type KeyColor } from "../../lib/keyColors";
import type { Outcome } from "./columns";
import { LogCharts } from "./LogCharts";
import { LogFilters } from "./LogFilters";
import { LogTable } from "./LogTable";
import { loadAllKeys, saveAllKeys } from "./logPrefs";

const PAGE_SIZES = [10, 25, 50] as const;

/** What a read answers when no key is selected, so the page renders its empty
 *  state instead of asking the API for a scope that is not there. */
const EMPTY_PAGE: LogPage = { records: [], total: 0, retained: 0, providers: [], series: null };

/** The request log for the selected key, or for every key the signed-in user
 *  has claimed at once. The API pages and filters the retained ring, so one
 *  poll transfers a page and a bucketed series rather than the whole log; the
 *  combined view is this page's own choice, so the shared key selection other
 *  pages read is left untouched. */
export function Log() {
  const { keyId, keys } = useKeys();
  const [allKeys, setAllKeys] = useState(loadAllKeys);

  // The read's filters. Search is server-side, so the typed query is settled
  // briefly before it becomes a request and a scope change.
  const [query, setQuery] = useState("");
  const settledQuery = useDebounced(query, 250);
  const [outcome, setOutcome] = useState<Outcome>("all");
  const [provider, setProvider] = useState("all");
  const [pageSize, setPageSize] = useState(25);
  const [page, setPage] = useState(1);

  const targetKey = allKeys ? ALL_KEYS : keyId;
  // The browser's UTC offset, so the chart's buckets land on the local clock
  // its labels are drawn against.
  const tz = useMemo(() => -new Date().getTimezoneOffset(), []);
  // A key's display name lives only in the browser, so a search that hits one
  // is resolved here and sent as ids the server can match.
  const queryKeys = useMemo(() => {
    const needle = settledQuery.trim().toLowerCase();
    if (needle === "") return "";
    return keys
      .filter((key) => keyDisplay(key).toLowerCase().includes(needle))
      .map((key) => key.id)
      .join(",");
  }, [keys, settledQuery]);

  // A new filter, key or page size starts again from page one; go back to page
  // one now rather than painting the old page against the new scope.
  const scope = JSON.stringify([targetKey, settledQuery, outcome, provider, pageSize]);
  const [scopeAtRender, setScopeAtRender] = useState(scope);
  if (scopeAtRender !== scope) {
    setScopeAtRender(scope);
    setPage(1);
  }

  const log = useApi<LogPage>(
    (signal) =>
      targetKey === ""
        ? Promise.resolve(EMPTY_PAGE)
        : fetchLog(
            {
              key: targetKey,
              limit: pageSize,
              offset: (page - 1) * pageSize,
              query: settledQuery,
              outcome,
              provider,
              qkeys: queryKeys === "" ? undefined : queryKeys,
              tz,
            },
            signal,
          ),
    [scope, page, tz],
    3000,
  );

  const { pageCount, current, start } = useClampedPage(page, log.data?.total ?? 0, pageSize, setPage);

  const chooseAllKeys = useCallback((value: boolean) => {
    setAllKeys(value);
    saveAllKeys(value);
  }, []);

  // Key names and colours live in app state, so the map is built here rather
  // than in the pure column definitions.
  const keyMeta = useMemo(
    () =>
      Object.fromEntries(
        keys.map((key) => [key.id, { label: keyDisplay(key), color: keyColor(key) }] as const),
      ) as Record<string, { label: string; color: KeyColor }>,
    [keys],
  );

  return (
    <ResourceView resource={log} loading="Loading log…" error="The API is unreachable.">
      {(data) => (
        <div className="flex flex-col gap-3">
          <LogFilters
            query={query}
            onQuery={setQuery}
            outcome={outcome}
            onOutcome={setOutcome}
            provider={provider}
            onProvider={setProvider}
            providers={data.providers}
            allKeys={allKeys}
            onAllKeys={chooseAllKeys}
            shown={data.total}
            total={data.retained}
          />

          {data.series && <LogCharts series={data.series} />}

          <LogTable rows={data.records} scopedEmpty={data.retained === 0} showKey={allKeys} keyMeta={keyMeta} />

          <Pager
            summary={
              data.total === 0
                ? "0 rows"
                : `${start + 1}–${Math.min(start + pageSize, data.total)} of ${data.total}`
            }
            page={current}
            pageCount={pageCount}
            pageSize={pageSize}
            pageSizes={PAGE_SIZES}
            onPage={setPage}
            onPageSize={setPageSize}
          />
        </div>
      )}
    </ResourceView>
  );
}
