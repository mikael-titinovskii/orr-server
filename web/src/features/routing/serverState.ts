import { useCallback, useEffect, useRef, useState } from "react";

/**
 * A view of one server-owned value with an optimistic local write.
 *
 * The value follows `serverValue` on every poll, except while a write is in
 * flight: `set` applies the click immediately and marks the field dirty, so the
 * echo of that same write (or a stale poll racing it) cannot flicker the control
 * back to the old value. Once the write settles, a server value that still
 * differs from what was written is adopted — the proxy made a different choice.
 *
 * `error` is true when the last write was rejected, so a page can say the change
 * did not save instead of swallowing it.
 */
export function useServerState<T>(
  serverValue: T,
  write: (value: T) => Promise<unknown>,
): { value: T; set: (value: T) => void; error: boolean } {
  const [value, setValue] = useState<T>(serverValue);
  const [error, setError] = useState(false);
  // A write is in flight: ignore server echoes until it settles.
  const dirty = useRef(false);
  // The latest server value, read without making the effect depend on identity.
  const server = useRef(serverValue);

  useEffect(() => {
    server.current = serverValue;
    if (dirty.current) return;
    setValue(serverValue);
  }, [serverValue]);

  const set = useCallback(
    (next: T) => {
      const startServer = server.current;
      setValue(next);
      setError(false);
      dirty.current = true;
      void write(next)
        .catch(() => {
          setError(true);
        })
        .finally(() => {
          dirty.current = false;
          // If the server settled on something else during the write, adopt it
          // now. A server value that never moved from where it started is the
          // pre-write echo — keep the optimistic value (matching the old
          // behaviour when a write fails).
          if (server.current !== next && server.current !== startServer) setValue(server.current);
        });
    },
    [write],
  );

  return { value, set, error };
}
