import { NAV } from "./nav";
import { displayName, initials } from "../lib/user";
import { useGuardrailAttention, useLiveStats, useSession } from "../state/app";

interface SidebarProps {
  active: string;
  onSelect: (id: string) => void;
  /** Whether each nav group is open, keyed by group id. */
  groupsOpen: Record<string, boolean>;
  onToggleGroup: (id: string) => void;
}

export function Sidebar({ active, onSelect, groupsOpen, onToggleGroup }: SidebarProps) {
  const { user, signOut } = useSession();
  const live = useLiveStats();
  const inFlight = live.stats?.in_flight ?? 0;
  const guardAttention = useGuardrailAttention();

  return (
    <aside className="flex w-56 shrink-0 flex-col border-r border-line bg-surface">
      <div className="flex h-12 items-center gap-2 px-4 text-sm tracking-widest text-accent">
        orr
        {inFlight > 0 && (
          <span
            title={`Handling traffic — ${inFlight} in flight`}
            className="inline-block h-2.5 w-2.5 animate-spin rounded-full border-2 border-accent/30 border-t-accent"
          />
        )}
        {live.status === "down" && (
          <span title="The management API is unreachable" className="inline-block h-2 w-2 rounded-full bg-danger" />
        )}
      </div>

      <nav className="flex flex-1 flex-col gap-0.5 px-2 py-2">
        {NAV.map((item) => {
          const children = item.children;
          const isGroup = !!children;
          const open = groupsOpen[item.id] ?? true;
          const groupActive = children?.some((c) => c.id === active) ?? false;
          return (
            <div key={item.id}>
              <button
                type="button"
                onClick={() => (isGroup ? onToggleGroup(item.id) : onSelect(item.id))}
                aria-current={item.id === active ? "page" : undefined}
                className={rowClass(item.id === active || (isGroup && !open && groupActive))}
              >
                <span className="flex min-w-0 items-center gap-2">
                  <span className="truncate">{item.label}</span>
                  {item.id === "guardrails" && guardAttention && (
                    <span
                      title="A request was blocked recently and has not been allowed or retried"
                      className="inline-block h-2 w-2 shrink-0 rounded-full bg-warn"
                    />
                  )}
                </span>
                {isGroup && <span className="text-[10px] text-muted">{open ? "▾" : "▸"}</span>}
              </button>

              {children && open && (
                <div className="mt-0.5 mb-1 ml-3 flex flex-col gap-0.5 border-l border-line pl-2">
                  {children.map((child) => (
                    <button
                      key={child.id}
                      type="button"
                      onClick={() => onSelect(child.id)}
                      aria-current={child.id === active ? "page" : undefined}
                      className={rowClass(child.id === active)}
                    >
                      <span className="truncate">{child.label}</span>
                    </button>
                  ))}
                </div>
              )}
            </div>
          );
        })}
      </nav>

      {user && (
        <footer className="border-t border-line px-3 py-3">
          <div className="flex items-center gap-2">
            <span className="flex h-8 w-8 shrink-0 items-center justify-center rounded-full bg-raised text-xs font-medium text-ink">
              {initials(displayName(user))}
            </span>
            <div className="min-w-0">
              <div className="truncate text-sm text-ink">{displayName(user)}</div>
              <div className="truncate text-[11px] text-muted">{user.email}</div>
            </div>
          </div>
          <button
            type="button"
            onClick={signOut}
            className="mt-2.5 w-full rounded-md border border-line px-2 py-1.5 text-xs text-muted transition-colors hover:bg-raised hover:text-ink"
          >
            Sign out
          </button>
        </footer>
      )}
    </aside>
  );
}

function rowClass(selected: boolean): string {
  return [
    "flex w-full items-center justify-between rounded px-3 py-1.5 text-left text-sm transition-colors",
    selected
      ? "bg-raised text-ink shadow-[inset_2px_0_0_0_var(--color-accent)]"
      : "text-muted hover:bg-raised hover:text-ink",
  ].join(" ");
}
