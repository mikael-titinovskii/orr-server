import type { ReactNode } from "react";

interface CardProps {
  children: ReactNode;
  className?: string;
}

/** The shared panel: a quietly raised surface with a hairline border. */
export function Card({ children, className }: CardProps) {
  return <div className={`rounded-lg border border-line bg-raised/60 p-3 ${className ?? ""}`}>{children}</div>;
}
