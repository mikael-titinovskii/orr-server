// The pure half of the Stopwatch page: what a session's scope is and which
// models it can measure. The traffic totals themselves are folded by the API's
// log summary, so the page no longer downloads the log to count it.

/** A session list's identity: the signed-in user, the key, and the model being
 *  timed. An empty model times every model of the key. */
export function stopwatchScope(user: string, key: string, model: string): string {
  return `${user}:${key}:${model}`;
}

/** The models a session can measure: the ones the key's retained log holds,
 *  since a session counts completed requests. The selected model is kept even
 *  once its records age out of the log, so the picker never silently widens the
 *  scope to every model. Sorted by model id. */
export function modelOptions(models: string[], model: string): string[] {
  const seen = new Set(models);
  if (model !== "") seen.add(model);
  return [...seen].sort();
}
