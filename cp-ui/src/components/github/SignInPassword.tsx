import { useId, useState, type FormEvent } from "react";
import { PASSWORD_ASK_TEXT } from "../../lib/github";
import { SECRET_INPUT_PROPS, color, fontSize, helpStyle, inputStyle, labelStyle } from "../../lib/theme";
import { Button } from "../ui/Button";

// SignInPassword asks an account that has a password for it before GitHub
// sign-in is turned on or off (help says which). It is asked once, before
// the first request. The password lives in this field only: it is sent with
// the one request and never stored. A native input, like every field that may
// hold a secret.
export function SignInPassword({ help, wrong, busy, submitLabel, onSubmit, onCancel }: {
  help: string;
  wrong: boolean;
  busy: boolean;
  submitLabel: string;
  onSubmit: (password: string) => void;
  onCancel?: () => void;
}) {
  const id = useId();
  const [password, setPassword] = useState("");
  const submit = (e: FormEvent) => {
    e.preventDefault();
    if (password !== "" && !busy) onSubmit(password);
  };
  return (
    <form onSubmit={submit} data-testid="github-signin-password" style={{ display: "flex", flexDirection: "column", gap: 8, textAlign: "left" }}>
      <label htmlFor={id} style={labelStyle}>Password</label>
      <input
        id={id}
        type="password"
        {...SECRET_INPUT_PROPS}
        autoFocus
        value={password}
        aria-invalid={wrong}
        aria-describedby={`${id}-help`}
        onChange={(e) => setPassword(e.target.value)}
        style={inputStyle}
      />
      <div id={`${id}-help`} role={wrong ? "alert" : undefined} style={{ ...helpStyle, fontSize: fontSize.sm, color: wrong ? color.danger : color.textSubtle }}>
        {wrong ? PASSWORD_ASK_TEXT.wrong : help}
      </div>
      <div style={{ display: "flex", gap: 8, justifyContent: "flex-end" }}>
        {onCancel && <Button size="sm" variant="ghost" type="button" disabled={busy} onClick={onCancel}>Cancel</Button>}
        <Button size="sm" variant="primary" type="submit" loading={busy} disabled={password === ""}>{submitLabel}</Button>
      </div>
    </form>
  );
}
