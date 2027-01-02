import { grantRoles, type TargetType } from "../../lib/access";
import { color, fontSize } from "../../lib/theme";
import { roleLabel, type Role } from "../../lib/workspaces";
import { ChevronDownIcon } from "../brand/icons";
import { Button } from "../ui/Button";
import { Menu } from "../ui/Menu";

// RoleMenu changes the role of one grant; plain text where there is only one.
export function RoleMenu({ of, type, role, busy, disabled, onChange }: { of: string; type: TargetType; role: Role; busy: boolean; disabled: boolean; onChange: (role: Role) => void }) {
  const roles = grantRoles(type);
  if (roles.length === 1) return <span style={{ padding: "0 10px", fontSize: fontSize.md, color: color.textMuted }}>{roleLabel(role)}</span>;
  return (
    <Menu
      label={`Role for ${of}`}
      align="end"
      items={roles.map((r) => ({ id: r, label: roleLabel(r), current: r === role, testId: `grant-role-${r}`, onSelect: () => r !== role && onChange(r) }))}
      trigger={(props) => (
        <Button {...props} size="sm" data-testid="grant-role" loading={busy} disabled={disabled} aria-label={`Role for ${of}: ${roleLabel(role)}. Change it`}>
          {roleLabel(role)}
          <ChevronDownIcon size={13} />
        </Button>
      )}
    />
  );
}
