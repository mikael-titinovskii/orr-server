import { useEffect, useRef } from "react";
import { fetchActiveModels, fetchRouting, setFavorite } from "../../api/client";
import { useApi, type Resource } from "../../api/useApi";
import { ResourceView } from "../../components/ResourceView";
import type { ModelActivity, RoutingData } from "../../api/types";
import { useKeys, useModelPrefs } from "../../state/app";
import { RoutingView } from "./RoutingView";

/** Picks the model, then hands the fetched table to the view. The view is keyed
 *  on the scope so its filters and selection start fresh for a new model. */
export function Routing() {
  const { keyId } = useKeys();
  const { dismissedModels, dismissModel, selectedModels, selectModel } = useModelPrefs();
  // An explicit pick outlives the page; with none, the API answers with the
  // first model of the catalog.
  const model = selectedModels[keyId] ?? "";
  const resource = useApi((signal) => fetchRouting(keyId, model, signal), [keyId, model], 15000);
  // The row's extra data loads lazily on the server: the first read starts the
  // endpoint and quality fetches, so ask again promptly while either is pending.
  usePendingRefetch(resource, `${keyId}:${model}`);
  // What is in play, per key: the models requests have recently been sent for.
  const activity = useApi((signal) => fetchActiveModels(keyId, signal), [keyId], 5000);

  return (
    <ResourceView resource={resource} loading="Loading routing…" error="The API is unreachable.">
      {(data) => {
        const currentModel = model === "" ? data.model : model;
        return (
          <RoutingView
            key={`${keyId}:${data.model}`}
            keyId={keyId}
            data={data}
            model={currentModel}
            onModelChange={(id) => selectModel(keyId, id)}
            onChanged={resource.reload}
            favorites={data.favorites}
            onToggleFavorite={(id) => void toggleFavorite(keyId, id, data.favorites, resource.reload)}
            activity={inPlay(activity.data ?? [], dismissedModels, keyId)}
            activityKnown={activity.loaded}
            onDismiss={(id) => dismissModel(keyId, id)}
          />
        );
      }}
    </ResourceView>
  );
}

/** The prompt re-ask while a model's endpoint list, quality scores, or the shared
 *  provider-location catalog are still loading. The server starts those fetches
 *  when the model is first read, so the next answer is usually enough; each wait
 *  doubles and it gives up after a few tries, leaving the normal poll to keep
 *  trying rather than the page hammering a dead endpoint. Once none is pending,
 *  nothing here runs and the page sits on its 15 s interval. */
const ENDPOINT_REFETCH_BASE_MS = 1000;
const ENDPOINT_REFETCH_MAX_MS = 8000;
const ENDPOINT_REFETCH_LIMIT = 4;

function usePendingRefetch(resource: Resource<RoutingData>, scope: string) {
  const { reload, data } = resource;
  const attempts = useRef(0);

  // A new key or model is a new endpoint list and quality cache; start its
  // backoff from scratch.
  useEffect(() => {
    attempts.current = 0;
  }, [scope]);

  // `data` is a dependency so each answer re-arms the next wait; keying on the
  // pending booleans alone would stop the chain after the first re-ask.
  useEffect(() => {
    if (!data || (!data.endpointsPending && !data.qualityPending && !data.locationsPending)) {
      attempts.current = 0;
      return;
    }
    if (attempts.current >= ENDPOINT_REFETCH_LIMIT) return;
    const delay = Math.min(ENDPOINT_REFETCH_BASE_MS * 2 ** attempts.current, ENDPOINT_REFETCH_MAX_MS);
    const timer = window.setTimeout(() => {
      attempts.current += 1;
      reload();
    }, delay);
    return () => window.clearTimeout(timer);
  }, [data, reload]);
}

/** Star or unstar one model, then reload so the row reflects what the database
 *  stored. A failed write is left to the reload, which shows the stored list. */
async function toggleFavorite(
  keyId: string,
  model: string,
  favorites: string[],
  reload: () => void,
): Promise<void> {
  try {
    await setFavorite(keyId, model, !favorites.includes(model));
  } catch {
    // The reload below still shows whatever the proxy recorded meanwhile.
  }
  reload();
}

/** What is in play, per key: the models requests have recently been sent for. A
 *  model cleared from the row stays cleared only until it is asked for again,
 *  which is what stops a dismissal from outliving the reason for it. A model
 *  with no recent requests is not offered: the picker already names the model on
 *  screen, and listing a model nothing has used as "in play" is how a catalog
 *  entry nobody ever asked for ends up looking like traffic. */
function inPlay(entries: ModelActivity[], dismissed: Record<string, number>, keyId: string): ModelActivity[] {
  const dismissedAt = (id: string): number | undefined => dismissed[`${keyId}:${id}`];
  return entries.filter((entry) => {
    const at = dismissedAt(entry.model);
    return at === undefined || new Date(entry.lastTs).getTime() > at;
  });
}
