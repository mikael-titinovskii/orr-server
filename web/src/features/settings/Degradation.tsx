import { fetchDegradation, setDegradation as requestDegradation } from "../../api/client";
import type { DegradationData } from "../../api/types";
import { useApi } from "../../api/useApi";
import { Card } from "../../components/Card";
import { Field } from "../../components/Field";
import { KeySelector } from "../../components/KeySelector";
import { Switch } from "../../components/Switch";
import { useKeys } from "../../state/app";
import { useServerState } from "../routing/serverState";

/** Settings → Degradation. The watchdog is a per-key switch: it compares a
 *  provider with that key's own earlier traffic and re-benchmarks it when it
 *  sags below the threshold. It only ever moves an automatic pin; a manual pin
 *  never moves. The threshold and window are instance-wide. */
export function Degradation() {
  const { keyId } = useKeys();
  const resource = useApi((signal) => fetchDegradation(keyId, signal), [keyId], 15000);

  return (
    <div className="flex max-w-3xl flex-col gap-4">
      <Card>
        <Field label="Key" hint="Degradation recovery is configured per key">
          <KeySelector className="w-56" />
        </Field>
      </Card>

      {keyId === "" ? (
        <p className="text-sm text-muted">Select a key to configure its degradation recovery.</p>
      ) : !resource.data ? (
        <p className="text-sm text-muted">{resource.error ? "The API is unreachable." : "Loading…"}</p>
      ) : (
        <DegradationCard keyId={keyId} data={resource.data} onChanged={resource.reload} />
      )}
    </div>
  );
}

/** The switch and the rule it applies. A child component so its `useServerState`
 *  mounts only once the read has landed. */
function DegradationCard({
  keyId,
  data,
  onChanged,
}: {
  keyId: string;
  data: DegradationData;
  onChanged: () => void;
}) {
  const { value, set, error } = useServerState(data.enabled, (enabled) =>
    requestDegradation(keyId, enabled).then(onChanged),
  );

  return (
    <Card>
      <Field label="Degradation recovery" hint="Re-benchmark a provider whose own traffic sags">
        <div className="flex items-center gap-3">
          <Switch checked={value} onChange={set} />
          <span className="text-xs text-muted">
            below {Math.round(data.threshold * 100)}% of baseline · {data.window}
          </span>
        </div>
      </Field>
      <p className="mt-3 text-[11px] text-muted">
        On by default for every key. The watchdog measures a provider against this key's own earlier
        traffic and re-benchmarks it when it falls below the threshold; being automatic-only, it
        never moves a manual pin.
      </p>
      {error && <p className="mt-2 text-xs text-danger">The change could not be saved.</p>}
    </Card>
  );
}
