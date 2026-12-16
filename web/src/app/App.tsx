import { useEffect, useState, type ComponentType } from "react";
import { Sidebar } from "./Sidebar";
import { DEFAULT_NAV_ID, NAV, resolveNavId, titleFor } from "./nav";
import { AppStateProvider, useGuardrailAttention, useSession } from "../state/app";
import { Routing } from "../features/routing/Routing";
import { Models } from "../features/models/Models";
import { ClientModels } from "../features/clientModels/ClientModels";
import { Expenses } from "../features/expenses/Expenses";
import { Log } from "../features/log/Log";
import { Guardrails } from "../features/guardrails/Guardrails";
import { RuleSets } from "../features/rulesets/RuleSets";
import { Settings } from "../features/settings/Settings";
import { Degradation } from "../features/settings/Degradation";
import { Stopwatch } from "../features/tools/Stopwatch";
import { Login } from "../features/auth/Login";

export function App() {
  return (
    <AppStateProvider>
      <Root />
    </AppStateProvider>
  );
}

/** Decides between the login gate and the dashboard once the first session read
 *  has landed, so a signed-in reload does not flash the login screen. */
function Root() {
  const { authReady, user } = useSession();
  if (!authReady) {
    return <div className="flex h-full items-center justify-center text-sm text-muted">Connecting…</div>;
  }
  if (!user) return <Login />;
  return <Shell />;
}

function Shell() {
  const [active, setActive] = useState(readHash);
  // One open/closed flag per nav group, so toggling Tools leaves Settings alone.
  const [groupsOpen, setGroupsOpen] = useState<Record<string, boolean>>(() =>
    Object.fromEntries(NAV.filter((item) => item.children).map((item) => [item.id, true])),
  );

  // The active page lives in the URL hash: reloads, back/forward and shared
  // links all land on the same page.
  useEffect(() => {
    const onHash = () => setActive(readHash());
    window.addEventListener("hashchange", onHash);
    return () => window.removeEventListener("hashchange", onHash);
  }, []);

  useEffect(() => {
    const want = `#${active}`;
    if (window.location.hash !== want) window.location.hash = want;
  }, [active]);

  const Page = PAGES[active];

  // Each page owns the data it reads: the key and the model are part of its
  // scope, so fetching them here would only thread them back down again.
  return (
    <div className="flex h-full">
      <AttentionTitle />
      <Sidebar
        active={active}
        onSelect={setActive}
        groupsOpen={groupsOpen}
        onToggleGroup={(id) => setGroupsOpen((open) => ({ ...open, [id]: !(open[id] ?? true) }))}
      />
      <main className="flex min-w-0 flex-1 flex-col">
        <header className="flex h-12 items-center border-b border-line px-4">
          <h1 className="text-sm text-ink">{titleFor(active)}</h1>
        </header>

        <section className="min-h-0 flex-1 overflow-auto p-4">
          <div className={FULL_WIDTH_PAGES.has(active) ? "" : "mx-auto max-w-[1200px]"}>
            {Page ? <Page /> : <p className="text-muted">Nothing here yet.</p>}
          </div>
        </section>
      </main>
    </div>
  );
}

/** Keeps the tab title and icon in step with the sidebar's attention dot. It
 *  renders nothing; consuming the 2-second stats poll here rather than in Shell
 *  keeps that re-render off the page tree. The icon matters because a browser
 *  with vertical tabs shows only it, so the title alone would go unseen. */
function AttentionTitle() {
  const attention = useGuardrailAttention();
  useEffect(() => {
    document.title = attention ? "orr - Attention required" : "orr";
    document
      .querySelector<HTMLLinkElement>('link[rel="icon"]')
      ?.setAttribute("href", attention ? "/favicon-attention.svg" : "/favicon.svg");
  }, [attention]);
  return null;
}

/** The page id in the URL hash, resolved to a leaf: a group id (#tools,
 *  #settings) opens its first child, and an unknown hash falls back to the
 *  default page. */
function readHash(): string {
  const id = window.location.hash.replace(/^#\/?/, "");
  return resolveNavId(id) ?? DEFAULT_NAV_ID;
}

/** The one route table: each nav leaf id to the page it renders. */
const PAGES: Record<string, ComponentType | undefined> = {
  routing: Routing,
  models: Models,
  "client-models": ClientModels,
  expenses: Expenses,
  log: Log,
  guardrails: Guardrails,
  rulesets: RuleSets,
  keys: Settings,
  degradation: Degradation,
  stopwatch: Stopwatch,
};

/** Pages whose main content is a table: they opt out of the shared content
 *  width and use the whole pane. */
const FULL_WIDTH_PAGES = new Set([
  "routing",
  "models",
  "expenses",
  "log",
  "guardrails",
  "rulesets",
  "keys",
  "stopwatch",
]);
