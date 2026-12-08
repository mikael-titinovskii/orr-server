// The Guardrails page's combined view — every key the user has claimed on one
// list — is a browser preference, so returning to the page (or reloading) keeps
// the view the person chose instead of snapping back to the shared key.

const STORAGE_KEY = "orr.guardrails.allKeys";

/** Whether a stored value asks for the combined view. Only "1" does; anything
 *  else, including nothing, leaves the page on the selected key. */
export function parseAllKeys(raw: string | null): boolean {
  return raw === "1";
}

/** The stored preference. Storage that is disabled or full just means the
 *  combined view has to be chosen again for this visit. */
export function loadAllKeys(): boolean {
  try {
    return parseAllKeys(window.localStorage.getItem(STORAGE_KEY));
  } catch {
    return false;
  }
}

export function saveAllKeys(allKeys: boolean): void {
  try {
    window.localStorage.setItem(STORAGE_KEY, allKeys ? "1" : "0");
  } catch {
    // Not worth surfacing — this visit still honours the choice.
  }
}
