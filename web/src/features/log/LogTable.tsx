import { useMemo } from "react";
import type { LogRecord } from "../../api/types";
import { KEY_DOT, defaultKeyColor, type KeyColor } from "../../lib/keyColors";
import { COLUMNS, rowKey, rowTone, type Column } from "./columns";

/** The log table. `scopedEmpty` distinguishes "no traffic recorded" from "the
 *  filters match nothing", since only the first is really empty. `showKey`
 *  prepends the Key column for the combined view, where rows come from more
 *  than one key and each must say which. The body scrolls inside a bounded pane
 *  so a larger page size never pushes the pager off the screen: the table keeps
 *  the height the page has, and the header stays visible while its rows
 *  scroll. */
export function LogTable({
  rows,
  scopedEmpty,
  showKey = false,
  keyMeta = {},
}: {
  rows: LogRecord[];
  scopedEmpty: boolean;
  showKey?: boolean;
  keyMeta?: Record<string, { label: string; color: KeyColor } | undefined>;
}) {
  const columns = useMemo<Column[]>(() => {
    if (!showKey) return COLUMNS;
    const keyColumn: Column = {
      id: "key",
      label: "Key",
      hint: "The key the request arrived on",
      align: "left",
      value: (record) => keyMeta[record.key]?.label ?? `#${record.key.slice(0, 8)}`,
      swatch: (record) => KEY_DOT[keyMeta[record.key]?.color ?? defaultKeyColor(record.key)],
    };
    return [keyColumn, ...COLUMNS];
  }, [showKey, keyMeta]);

  return (
    <div className="w-full overflow-hidden rounded-lg border border-line">
      <div className="max-h-[70vh] overflow-auto">
        <table className="w-full border-collapse text-xs leading-tight whitespace-nowrap">
          <thead>
            <tr className="border-b border-line bg-raised text-xs text-muted">
              {columns.map((column) => (
                <th
                  key={column.id}
                  title={column.hint}
                  className={`sticky top-0 bg-raised px-1 py-1.5 font-normal ${
                    column.align === "left" ? "text-left" : "text-center"
                  }`}
                >
                  {column.label}
                </th>
              ))}
            </tr>
          </thead>
          <tbody>
            {rows.map((record, index) => {
              const tone = rowTone(record);
              const stripe = index % 2 === 1 ? "bg-raised/40" : "";
              const color = tone === "error" ? "text-danger" : tone === "warn" ? "text-warn" : "text-ink";
              // The index is part of the key because `ts` is second-precision:
              // two requests in one second (or two keys in the combined view)
              // share it, and duplicate keys leave stale rows behind when the
              // page changes, growing the table on every Prev/Next.
              return (
                <tr key={rowKey(record, index)} className={`${stripe} hover:bg-line`}>
                  {columns.map((column) => {
                    const hint = column.cellHint?.(record);
                    const cued = !!hint;
                    return (
                      <td
                        key={column.id}
                        title={cued ? hint : undefined}
                        className={`px-1 py-0.5 tabular-nums ${
                          column.align === "left" ? "text-left" : "text-center"
                        } ${color} ${cued ? "cursor-help underline decoration-dotted underline-offset-2" : ""}`}
                      >
                        {column.swatch && (
                          <span
                            aria-hidden
                            className={`mr-1 inline-block h-2 w-2 rounded-full align-middle ${column.swatch(record)}`}
                          />
                        )}
                        {column.value(record)}
                      </td>
                    );
                  })}
                </tr>
              );
            })}
            {rows.length === 0 && (
              <tr>
                <td colSpan={columns.length} className="px-2 py-4 text-center text-muted">
                  {scopedEmpty ? "No requests recorded yet." : "No requests match."}
                </td>
              </tr>
            )}
          </tbody>
        </table>
      </div>
    </div>
  );
}
