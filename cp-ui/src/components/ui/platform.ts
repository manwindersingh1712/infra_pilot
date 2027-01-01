// isApple says whether the keyboard has a Command key, for shortcut labels
// and for which modifier a shortcut listens to.
export function isApple(platform = navigator.platform): boolean {
  return /^(mac|iphone|ipad|ipod)/i.test(platform);
}

// shortcutLabel turns "mod+k" into "⌘K" on Apple and "Ctrl K" elsewhere.
export function shortcutLabel(keys: string, apple: boolean): string {
  const names: Record<string, string> = apple
    ? { mod: "⌘", shift: "⇧", alt: "⌥", enter: "↵", escape: "esc" }
    : { mod: "Ctrl", shift: "Shift", alt: "Alt", enter: "Enter", escape: "Esc" };
  return keys
    .split("+")
    .map((k) => names[k.toLowerCase()] ?? k.toUpperCase())
    .join(apple ? "" : " ");
}
