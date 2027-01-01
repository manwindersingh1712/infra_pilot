import type { ReactNode } from "react";
import { Section } from "./Sections";

// SourceSection is where the service's code or image comes from. card is the
// slot above the fields for a connected source.
export function SourceSection({ purpose, card, children }: { purpose: string; card?: ReactNode; children: ReactNode }) {
  return (
    <Section id="source" title="Source" purpose={purpose}>
      {card}
      {children}
    </Section>
  );
}
