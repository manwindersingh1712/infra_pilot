// focusSettingsNav gives the focus a visible place when the control that had
// it is gone (Discard, Save).
export function focusSettingsNav() {
  const nav = document.querySelector<HTMLElement>("[data-settings-nav]");
  (nav?.querySelector<HTMLElement>('[aria-current="true"]') ?? nav)?.focus({ preventScroll: true });
}
