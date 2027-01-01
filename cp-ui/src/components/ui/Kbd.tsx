import { color, font, fontSize, radius } from "../../lib/theme";
import { isApple, shortcutLabel } from "./platform";

// Kbd shows a shortcut, e.g. keys="mod+k".
export function Kbd({ keys }: { keys: string }) {
  return (
    <kbd
      style={{
        fontFamily: font.mono, fontSize: fontSize.xs, lineHeight: "16px", padding: "0 5px", borderRadius: radius.sm,
        border: `1px solid ${color.borderStrong}`, color: color.textSubtle, whiteSpace: "nowrap",
      }}
    >
      {shortcutLabel(keys, isApple())}
    </kbd>
  );
}
