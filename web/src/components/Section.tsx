import type { ReactNode } from "react";

interface SectionProps {
  /** The small uppercase heading that opens the section. */
  title: string;
  children: ReactNode;
  className?: string;
}

/** A titled block: the shared uppercase micro-heading over its content. */
export function Section({ title, children, className }: SectionProps) {
  return (
    <section className={className}>
      <h2 className="text-xs uppercase tracking-wider text-muted">{title}</h2>
      {children}
    </section>
  );
}
