import { useMemo, useState } from "react";
import { fetchRuleSets } from "../../api/client";
import { useApi } from "../../api/useApi";
import { ResourceView } from "../../components/ResourceView";
import { Card } from "../../components/Card";
import type { RuleSet, RuleSetRule, RuleSetsData } from "../../api/types";

/** Rule sets → the compiled-in guardrail engine. A rule set is a set of rules
 *  that judge one surface and answer with the rule that tripped. This page
 *  lists what the instance ships, which rule sets and rules are switched off,
 *  and the mode the engine runs under. */
export function RuleSets() {
  const resource = useApi((signal) => fetchRuleSets(signal), [], 60000);
  return (
    <ResourceView resource={resource} loading="Loading rule sets…" error="The API is unreachable.">
      {(data) => <RuleSetsView data={data} />}
    </ResourceView>
  );
}

function RuleSetsView({ data }: { data: RuleSetsData }) {
  const [query, setQuery] = useState("");
  const needle = query.trim().toLowerCase();
  const ruleSets = useMemo(
    () => data.ruleSets.map((ruleSet) => ({ ...ruleSet, rules: ruleSet.rules.filter((rule) => matches(rule, needle)) })),
    [data.ruleSets, needle],
  );

  return (
    <div className="flex flex-col gap-4">
      <Card className="flex flex-wrap items-center gap-x-6 gap-y-3">
        <EngineStat label="Mode" value={data.mode} />
        <EngineStat label="Action" value={data.action} />
        <input
          value={query}
          onChange={(event) => setQuery(event.target.value)}
          placeholder="Filter rules…"
          aria-label="Filter rules"
          className="ml-auto w-56 rounded-md border border-line bg-surface px-2 py-1.5 text-xs text-ink outline-none placeholder:text-muted focus:border-accent"
        />
      </Card>

      {ruleSets.map((ruleSet) => (
        <RuleSetSection key={ruleSet.name} ruleSet={ruleSet} />
      ))}
    </div>
  );
}

function EngineStat({ label, value }: { label: string; value: string }) {
  return (
    <div className="flex flex-col gap-1">
      <span className="text-[10px] uppercase tracking-wider text-muted">{label}</span>
      <span className="rounded-md border border-line bg-surface px-2 py-1 text-xs text-ink">{value}</span>
    </div>
  );
}

function RuleSetSection({ ruleSet }: { ruleSet: RuleSet }) {
  return (
    <Card>
      <div className="flex flex-wrap items-center gap-2">
        <span className="text-sm font-medium text-ink">{ruleSet.name}</span>
        <span
          className={`rounded px-1.5 py-0.5 text-[10px] ${
            ruleSet.enabled ? "bg-accent/10 text-accent" : "bg-line text-muted"
          }`}
        >
          {ruleSet.enabled ? "on" : "off"}
        </span>
        {ruleSet.surfaces.map((surface) => (
          <span key={surface} className="rounded border border-line px-1.5 py-0.5 text-[10px] text-muted">
            {surface}
          </span>
        ))}
        <span className="ml-auto text-[11px] text-muted">{ruleSet.rules.length} rules</span>
      </div>
      {ruleSet.rules.length === 0 ? (
        <p className="mt-3 text-xs text-muted">No matching rules.</p>
      ) : (
        <RuleTable rules={ruleSet.rules} />
      )}
    </Card>
  );
}

function RuleTable({ rules }: { rules: RuleSetRule[] }) {
  return (
    <div className="mt-3 overflow-x-auto rounded-lg border border-line">
      <table className="w-full border-collapse text-xs">
        <thead>
          <tr className="border-b border-line bg-raised text-[10px] uppercase tracking-wider text-muted">
            <th className="px-3 py-1.5 text-left font-normal">Rule</th>
            <th className="px-3 py-1.5 text-left font-normal">Surface</th>
            <th className="px-3 py-1.5 text-left font-normal">Reason</th>
          </tr>
        </thead>
        <tbody>
          {rules.map((rule) => (
            <tr
              key={`${rule.surface}:${rule.tool}:${rule.id}`}
              className={`align-top ${rule.enabled ? "" : "opacity-50"}`}
            >
              <td className="whitespace-nowrap px-3 py-1.5 font-mono text-ink">{rule.id}</td>
              <td className="whitespace-nowrap px-3 py-1.5 text-muted">
                {rule.tool ? `${rule.surface} · ${rule.tool}` : rule.surface}
              </td>
              <td className="px-3 py-1.5 text-muted">{rule.reason}</td>
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}

/** A rule matches the filter when the needle appears in its id, reason, surface
 *  or tool; an empty needle matches everything. */
function matches(rule: RuleSetRule, needle: string): boolean {
  if (needle === "") return true;
  return (
    rule.id.toLowerCase().includes(needle) ||
    rule.reason.toLowerCase().includes(needle) ||
    rule.surface.includes(needle) ||
    rule.tool.includes(needle)
  );
}
