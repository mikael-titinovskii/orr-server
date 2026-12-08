import type { ProviderRow } from "../../api/types";
import { COLUMNS, cellColor, isNumeric, type SortKey } from "./columns";
import { flagSummary } from "./flags";
import { SortHeader } from "./SortHeader";

export function RoutingTable({
  rows,
  bounds,
  dayFactor,
  selectedTag,
  pinManual,
  pinnedTag,
  autoTag,
  testing,
  pad,
  padX,
  sort,
  onSelect,
  onChangePin,
  onTest,
  onSort,
  onSortShift,
  onRemoveSort,
}: {
  rows: ProviderRow[];
  bounds: Record<string, [number, number]>;
  dayFactor: number;
  selectedTag: string | undefined;
  pinManual: boolean;
  pinnedTag: string | null;
  autoTag: string | null;
  testing: Record<string, boolean>;
  pad: string;
  padX: string;
  sort: SortKey[];
  onSelect: (tag: string) => void;
  onChangePin: (provider: string | null) => void;
  onTest: (tag: string) => void;
  onSort: (id: string) => void;
  onSortShift: (id: string) => void;
  onRemoveSort: (id: string) => void;
}) {
  return (
    <div className="w-full overflow-x-auto rounded-lg border border-line pb-px">
      <table className="w-full min-w-fit select-none border-collapse text-sm leading-3">
        <thead>
          <tr className="border-b border-line bg-raised text-xs whitespace-nowrap text-muted">
            <th className={`${padX} py-2 text-center font-normal`}>Pin</th>
            <SortHeader
              id="provider"
              label="Provider"
              hint="Endpoint tag. ◆ manual pin, ◇ automatic pin; blank cells mean no data"
              align="left"
              padX={padX}
              sort={sort}
              onClick={onSort}
              onShiftClick={onSortShift}
              onRemove={onRemoveSort}
            />
            <th className={`w-5 ${padX} py-2`} aria-hidden />
            {COLUMNS.map((c) => (
              <SortHeader
                key={c.id}
                id={c.id}
                label={c.label}
                hint={c.hint}
                align={c.style === "text" ? "center" : "right"}
                padX={padX}
                sort={sort}
                onClick={onSort}
                onShiftClick={onSortShift}
                onRemove={onRemoveSort}
              />
            ))}
            <th className={`${padX} py-2 text-right font-normal`}>Test</th>
            {/* A trailing spacer column absorbs the pane width left over by the
                content-sized columns, so they stay packed at the left and the
                table still reaches the card's right edge. */}
            <th className="w-full bg-raised" aria-hidden />
          </tr>
        </thead>
        <tbody>
          {rows.map((row, index) => (
            <RoutingRow
              key={row.tag}
              row={row}
              index={index}
              bounds={bounds}
              dayFactor={dayFactor}
              selectedTag={selectedTag}
              pinManual={pinManual}
              pinnedTag={pinnedTag}
              autoTag={autoTag}
              testing={testing}
              pad={pad}
              padX={padX}
              onSelect={onSelect}
              onChangePin={onChangePin}
              onTest={onTest}
            />
          ))}
        </tbody>
      </table>
    </div>
  );
}

function RoutingRow({
  row,
  index,
  bounds,
  dayFactor,
  selectedTag,
  pinManual,
  pinnedTag,
  autoTag,
  testing,
  pad,
  padX,
  onSelect,
  onChangePin,
  onTest,
}: {
  row: ProviderRow;
  index: number;
  bounds: Record<string, [number, number]>;
  dayFactor: number;
  selectedTag: string | undefined;
  pinManual: boolean;
  pinnedTag: string | null;
  autoTag: string | null;
  testing: Record<string, boolean>;
  pad: string;
  padX: string;
  onSelect: (tag: string) => void;
  onChangePin: (provider: string | null) => void;
  onTest: (tag: string) => void;
}) {
  const isSelected = row.tag === selectedTag;
  const blocked = !!row.blocked;
  const marker = blocked
    ? ""
    : pinManual
      ? row.tag === pinnedTag
        ? "◆"
        : ""
      : row.tag === autoTag
        ? "◇"
        : "";
  const stripe = isSelected ? "bg-accent/25" : index % 2 === 1 ? "bg-raised/40 hover:bg-line" : "hover:bg-line";
  return (
    <tr
      onClick={() => onSelect(row.tag)}
      onDoubleClick={() => {
        if (row.blocked) return;
        onChangePin(pinnedTag === row.tag ? null : row.tag);
      }}
      className={`group ${stripe}`}
    >
      <td className={`${padX} ${pad} text-center`}>
        {blocked ? (
          <span className="text-danger" title={`Inaccessible · ${row.blocked} · cannot be pinned`}>
            ⊘
          </span>
        ) : (
          <span className="inline-block w-3 text-accent">{marker}</span>
        )}
      </td>
      <td className={`whitespace-nowrap ${padX} ${pad} text-left text-ink`}>{row.tag}</td>
      <td className={`${padX} ${pad} text-center`}>
        <span className="inline-flex h-3 w-3 items-center justify-center align-middle">
          {testing[row.tag] && <span className="h-3 w-3 animate-spin rounded-full border-2 border-line border-t-accent" />}
        </span>
      </td>
      {COLUMNS.map((c) => {
        if (c.style === "text") {
          return (
            <td key={c.id} className={`${padX} ${pad} whitespace-nowrap text-center`}>
              <FlagCell codes={c.codes?.(row) ?? []} />
            </td>
          );
        }
        const v = c.get(row, dayFactor);
        const color = isNumeric(v) ? cellColor(c, v, bounds[c.id]) : undefined;
        return (
          <td key={c.id} className={`${padX} ${pad} text-right font-medium tabular-nums`} style={color ? { color } : undefined}>
            {isNumeric(v) ? c.format(v) : ""}
          </td>
        );
      })}
      <td className={`${padX} ${pad} text-right`}>
        {/* A provider already being measured keeps its spinner and loses its
            test button; every other row stays testable. */}
        {!testing[row.tag] && (
          <button
            type="button"
            onClick={(e) => {
              e.stopPropagation();
              onTest(row.tag);
            }}
            className="rounded border border-line bg-surface px-1.5 py-0 text-[11px] text-muted opacity-0 group-hover:opacity-100 hover:text-ink focus-visible:opacity-100"
          >
            test
          </button>
        )}
      </td>
      <td className="w-full" aria-hidden />
    </tr>
  );
}

/** A cell of emoji flags: at most three, plus a count of the rest. The full
 *  declared list stays in the title, since a provider can declare twenty. */
function FlagCell({ codes }: { codes: string[] }) {
  if (codes.length === 0) return null;
  const { flags, more } = flagSummary(codes);
  return (
    <span className="text-[15px] leading-none" title={codes.join(", ")}>
      {flags}
      {more > 0 && <span className="ml-1 align-middle text-[10px] text-muted">+{more}</span>}
    </span>
  );
}
