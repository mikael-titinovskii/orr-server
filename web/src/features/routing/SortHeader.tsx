import type { SortKey } from "./columns";

/** A sortable table header. A plain click sorts by this column alone; a
 *  shift-click adds or removes it as a secondary sort. When more than one sort
 *  is active the header shows its position and a × to drop it. */
export function SortHeader({
  id,
  label,
  hint,
  align,
  padX,
  sort,
  onClick,
  onShiftClick,
  onRemove,
}: {
  id: string;
  label: string;
  hint: string;
  align: "left" | "right" | "center";
  padX: string;
  sort: SortKey[];
  onClick: (id: string) => void;
  onShiftClick: (id: string) => void;
  onRemove: (id: string) => void;
}) {
  const index = sort.findIndex((s) => s.id === id);
  const active = index >= 0;
  const dir = active ? sort[index].dir : null;
  const alignClass = align === "left" ? "text-left" : align === "right" ? "text-right" : "text-center";
  return (
    <th className={`${padX} py-2 font-normal ${alignClass}`}>
      <span className="inline-flex items-center gap-1">
        <button
          type="button"
          onClick={(e) => (e.shiftKey ? onShiftClick(id) : onClick(id))}
          className={active ? "text-ink" : "hover:text-ink"}
          title={`${hint}\nClick to sort · Shift+click to add a secondary sort`}
        >
          {label}
          {dir ? (dir === "asc" ? " ▲" : " ▼") : ""}
          {active && sort.length > 1 ? String(index + 1) : ""}
        </button>
        {active && sort.length > 1 && (
          <button type="button" onClick={() => onRemove(id)} className="text-muted hover:text-ink" title="Remove from sort">
            ×
          </button>
        )}
      </span>
    </th>
  );
}
