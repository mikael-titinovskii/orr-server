import { useKeys } from "../state/app";
import { ALL_KEYS, keyDisplay } from "../api/types";
import { KEY_DOT, keyColor } from "../lib/keyColors";
import { Combobox } from "./Combobox";

/** The key picker, shared by every page. Searchable, with a button that steps to
 *  the next key (wrapping) so a quick key switch needs no menu. Reads only the
 *  keys context, so the 2-second stats poll does not re-render it.
 *
 *  `allKeys` opts a page into an "All keys" entry above the keys — the combined
 *  view the Log page offers. Choosing it keeps the shared selection untouched,
 *  because the pages that cannot read across keys still have one. */
export function KeySelector({
  className,
  allKeys,
}: {
  className?: string;
  allKeys?: { selected: boolean; onChange: (selected: boolean) => void };
}) {
  const { keys, keyId, setKeyId } = useKeys();

  const index = keys.findIndex((key) => key.id === keyId);
  const next = keys.length > 1 ? keys[(index + 1) % keys.length] : undefined;
  const combined = allKeys?.selected ?? false;

  const options = [
    ...(allKeys ? [{ value: ALL_KEYS, label: "All keys", hint: "every key you have claimed" }] : []),
    ...keys.map((key) => ({
      value: key.id,
      label: keyDisplay(key),
      hint: `#${key.short}`,
      swatch: KEY_DOT[keyColor(key)],
    })),
  ];

  const choose = (value: string) => {
    if (value === ALL_KEYS) {
      allKeys?.onChange(true);
      return;
    }
    allKeys?.onChange(false);
    setKeyId(value);
  };

  return (
    <div className={`flex items-center gap-2 ${className ?? ""}`}>
      <Combobox
        ariaLabel="Key"
        className="min-w-0 flex-1"
        value={combined ? ALL_KEYS : keyId}
        onChange={choose}
        placeholder="Select key"
        options={options}
      />
      <button
        type="button"
        onClick={() => next && setKeyId(next.id)}
        disabled={!next || combined}
        aria-label="Select next key"
        title={combined ? "All keys selected" : next ? `Next key: ${keyDisplay(next)}` : "Only one key"}
        className="shrink-0 rounded-md border border-line bg-surface px-2 py-1.5 text-xs leading-none text-muted hover:text-ink disabled:cursor-not-allowed disabled:opacity-50"
      >
        →
      </button>
    </div>
  );
}
