import { color, fontSize, weight, radius } from "../../lib/theme";
import { Button } from "../ui/Button";
import { Section } from "./Sections";

// DangerZone is the last section of every service's Settings, also when the
// settings could not be loaded. onDelete opens the dialog that asks and, for
// a database, offers to keep the data.
export function DangerZone({ name, managed, onDelete }: { name: string; managed: boolean; onDelete: () => void }) {
  return (
    <Section id="danger" title="Danger zone" tone="danger">
      <div style={{ display: "flex", flexWrap: "wrap", alignItems: "center", gap: 16, border: `1px solid ${color.dangerBorder}`, borderRadius: radius.card, padding: 16 }}>
        <div style={{ flex: "1 1 260px", minWidth: 0 }}>
          <div style={{ fontWeight: weight.medium, overflowWrap: "anywhere" }}>Delete {name}</div>
          <div style={{ marginTop: 2, fontSize: fontSize.md, color: color.textMuted }}>
            {managed
              ? "Stops the database and removes it from the project. You choose whether to keep or erase its data."
              : "Stops the service and removes it from the project, with its public URL and variables. This cannot be undone."}
          </div>
        </div>
        <Button variant="danger" data-testid="delete-service" onClick={onDelete}>Delete service</Button>
      </div>
    </Section>
  );
}
