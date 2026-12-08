// Country codes as emoji flags. Pure, so the routing table and its tests agree
// on exactly what a code renders as.

/** The flag emoji for a two-letter ISO 3166-1 alpha-2 code. Anything that is not
 *  two ASCII letters is returned unchanged, so a malformed value shows rather
 *  than disappearing; on platforms without flag glyphs the pair still reads as
 *  the country code. */
export function flagFor(code: string): string {
  const upper = code.trim().toUpperCase();
  if (!/^[A-Z]{2}$/.test(upper)) return upper;
  return String.fromCodePoint(
    0x1f1e6 + upper.charCodeAt(0) - "A".charCodeAt(0),
    0x1f1e6 + upper.charCodeAt(1) - "A".charCodeAt(0),
  );
}

/** The flags a cell shows and how many codes are left over. A provider can
 *  declare twenty datacenter countries, so the cell stays narrow and the full
 *  list belongs in its title. */
export function flagSummary(codes: string[], limit = 3): { flags: string; more: number } {
  const shown = codes.slice(0, limit);
  return { flags: shown.map(flagFor).join(""), more: codes.length - shown.length };
}
