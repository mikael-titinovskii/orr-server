import { KEY_DOT, defaultKeyColor, type KeyColor } from "../../lib/keyColors";

/** What a key badge needs for one claimed key — the same label and colour the
 *  Log's Key column shows. An id the page has never seen falls back to its short
 *  hash and default colour. */
export type KeyMeta = Record<string, { label: string; color: KeyColor; short: string } | undefined>;

/** The display name for a key id, falling back to its short hash. */
export function keyLabel(keyMeta: KeyMeta, id: string): string {
  return keyMeta[id]?.label ?? `#${id.slice(0, 8)}`;
}

/** A key's coloured dot and label, the same pair the Log's Key column shows. */
export function KeyTag({ id, keyMeta }: { id: string; keyMeta: KeyMeta }) {
  const color = keyMeta[id]?.color ?? defaultKeyColor(id);
  return (
    <span className="inline-flex items-center gap-1" title="The key the request arrived on">
      <span aria-hidden className={`inline-block h-2 w-2 rounded-full ${KEY_DOT[color]}`} />
      <span className="text-ink">{keyLabel(keyMeta, id)}</span>
    </span>
  );
}
