import { useCallback, useEffect, useRef, useState } from "react";

export interface Resource<T> {
  data: T | null;
  /** True when the most recent load failed. A later success clears it. */
  error: boolean;
  /** True once the first attempt has ended, success or failure. */
  loaded: boolean;
  reload: () => void;
}

/**
 * Polls `load` every intervalMs and re-runs it when `deps` change.
 *
 * `load` is read from a ref, so a caller can pass an inline closure over the
 * current key or model without restarting the poll on every render; `deps` is
 * what actually decides when a new scope begins. An interval tick is skipped
 * while a load is still in flight, so a slow endpoint cannot pile up requests.
 */
export function useApi<T>(
  load: (signal: AbortSignal) => Promise<T>,
  deps: ReadonlyArray<unknown>,
  intervalMs: number,
): Resource<T> {
  const [data, setData] = useState<T | null>(null);
  const [error, setError] = useState(false);
  const [loaded, setLoaded] = useState(false);
  const [nonce, setNonce] = useState(0);
  const loader = useRef(load);
  // Keep the ref current from an effect rather than during render: a ref written
  // during render is untracked by React and can tear under concurrent rendering.
  useEffect(() => {
    loader.current = load;
  }, [load]);
  const inFlight = useRef(false);

  const scope = JSON.stringify(deps);

  useEffect(() => {
    const controller = new AbortController();
    let stopped = false;
    inFlight.current = false;
    const run = async () => {
      if (inFlight.current) return;
      inFlight.current = true;
      try {
        const value = await loader.current(controller.signal);
        if (!stopped) {
          setData(value);
          setError(false);
        }
      } catch {
        if (!stopped) setError(true);
      } finally {
        if (!stopped) {
          inFlight.current = false;
          setLoaded(true);
        }
      }
    };
    void run();
    const timer = window.setInterval(run, intervalMs);
    return () => {
      stopped = true;
      controller.abort();
      window.clearInterval(timer);
    };
  }, [intervalMs, nonce, scope]);

  const reload = useCallback(() => setNonce((value) => value + 1), []);
  return { data, error, loaded, reload };
}
