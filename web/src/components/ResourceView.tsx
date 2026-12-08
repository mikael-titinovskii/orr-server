import type { ReactNode } from "react";
import type { Resource } from "../api/useApi";

interface ResourceViewProps<T> {
  resource: Resource<T>;
  /** Shown while the first load is still in flight. */
  loading: string;
  /** When true, the loaded data is treated as empty and `children` is skipped. */
  empty?: boolean;
  /** Message for the empty branch. */
  emptyMessage?: string;
  /** Message for a failed first load. */
  error?: string;
  children: (data: T) => ReactNode;
}

/** Renders the shared load/error/empty branches around a `useApi` resource and
 *  hands the loaded value to its children. */
export function ResourceView<T>({
  resource,
  loading,
  empty = false,
  emptyMessage = "Nothing to show yet.",
  error = "The API is unreachable.",
  children,
}: ResourceViewProps<T>) {
  if (resource.data === null) {
    return <p className="text-muted">{resource.error ? error : loading}</p>;
  }
  if (empty) return <p className="text-muted">{emptyMessage}</p>;
  return <>{children(resource.data)}</>;
}
