import { useEffect, useRef } from "react";
import { SECRET_INPUT_PROPS, color, font, fontSize, inputStyle, weight } from "../../lib/theme";
import { inviteLink, type CreatedInvite } from "../../lib/workspaces";
import { Button } from "../ui/Button";
import { Card } from "../ui/Card";
import { CopyButton } from "../ui/CopyButton";

// InviteLink shows the link of an invite just made, selected and ready to
// copy. It is in the answer that made it and nowhere else.
export function InviteLink({ invite, onDone }: { invite: CreatedInvite; onDone: () => void }) {
  const input = useRef<HTMLInputElement>(null);
  const link = inviteLink(window.location.origin, invite.token);
  useEffect(() => {
    input.current?.focus();
    input.current?.select();
  }, [invite.id]);
  return (
    <Card tone="info" data-testid="invite-created">
      <div id="invite-link-note">
        <div style={{ fontWeight: weight.medium, overflowWrap: "anywhere" }}>Send this link to {invite.email}</div>
        <div style={{ marginTop: 2, fontSize: fontSize.md, color: color.textMuted }}>No email was sent: copy the link and send it yourself. It is shown only now. If you lose it, create a new invite.</div>
      </div>
      <div style={{ display: "flex", gap: 8, marginTop: 12 }}>
        <input ref={input} type="text" readOnly aria-label="Invite link" aria-describedby="invite-link-note" data-testid="invite-link" value={link} className="cp-input" {...SECRET_INPUT_PROPS} onFocus={(e) => e.currentTarget.select()} style={{ ...inputStyle, flex: 1, minWidth: 0, fontFamily: font.mono, fontSize: fontSize.sm }} />
        <CopyButton label="Copy link" variant="primary" testId="invite-copy" value={link} />
        <Button variant="ghost" onClick={onDone}>Done</Button>
      </div>
    </Card>
  );
}
