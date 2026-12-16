export interface NavChild {
  id: string;
  label: string;
}

export interface NavItem {
  id: string;
  label: string;
  children?: NavChild[];
}

export const NAV: NavItem[] = [
  { id: "routing", label: "Routing" },
  { id: "client-models", label: "Client models" },
  { id: "expenses", label: "Expenses" },
  { id: "log", label: "Log" },
  { id: "guardrails", label: "Guardrails" },
  { id: "rulesets", label: "Rule sets" },
  { id: "models", label: "Models stats" },
  { id: "tools", label: "Tools", children: [{ id: "stopwatch", label: "Stopwatch" }] },
  {
    id: "settings",
    label: "Settings",
    children: [
      { id: "keys", label: "Keys" },
      { id: "degradation", label: "Degradation" },
    ],
  },
];

export function titleFor(id: string): string {
  for (const item of NAV) {
    if (item.id === id) return item.label;
    const child = item.children?.find((c) => c.id === id);
    if (child) return `${item.label} / ${child.label}`;
  }
  return "";
}

/** True for a page id that the hash may point at (a leaf, or a group's id). */
export function isNavId(id: string): boolean {
  return resolveNavId(id) !== null;
}

/** The leaf page an id resolves to: a group id resolves to its first child, a
 *  leaf to itself, an unknown id to null. This is what keeps `#settings` and
 *  `#tools` from landing on a page that renders nothing. */
export function resolveNavId(id: string): string | null {
  for (const item of NAV) {
    if (item.id === id) return item.children?.[0]?.id ?? item.id;
    const child = item.children?.find((c) => c.id === id);
    if (child) return child.id;
  }
  return null;
}

export const DEFAULT_NAV_ID = "routing";
