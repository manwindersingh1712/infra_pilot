import { getUserEmail } from "../lib/api";
import { color, fontSize, weight } from "../lib/theme";
import { SignOutIcon } from "./brand/icons";
import { Menu, type MenuItem } from "./ui/Menu";

// AccountMenu (ui-polish next step 5, D4) is the header's account button on
// every signed-in page: the user's initial, and a menu with their email and
// Sign out. extraItems is a group between the two (GitHub, Plan 5 Task 7).
export function AccountMenu({ onSignOut, onOpen, extraItems = [] }: { onSignOut: () => void; onOpen?: () => void; extraItems?: MenuItem[] }) {
  const email = getUserEmail();
  const initial = (Array.from(email.trim())[0] ?? "?").toUpperCase();
  return (
    <Menu
      label="Account"
      align="end"
      width={220}
      onOpen={onOpen}
      trigger={(props) => (
        <button
          {...props}
          type="button"
          aria-label={email ? `Account menu for ${email}` : "Account menu"}
          className="cp-btn cp-btn--secondary"
          style={{ width: 28, height: 28, padding: 0, borderRadius: "50%", fontSize: fontSize.md, fontWeight: weight.semibold, lineHeight: 1 }}
        >
          {initial}
        </button>
      )}
      header={
        <>
          <div style={{ fontSize: fontSize.sm, color: color.textSubtle }}>Signed in as</div>
          <div title={email} style={{ fontSize: fontSize.md, color: color.text, overflow: "hidden", textOverflow: "ellipsis", whiteSpace: "nowrap" }}>
            {email || "Unknown account"}
          </div>
        </>
      }
      items={[...extraItems, { id: "sign-out", label: "Sign out", icon: <SignOutIcon size={16} />, separator: extraItems.length > 0, onSelect: onSignOut }]}
    />
  );
}
