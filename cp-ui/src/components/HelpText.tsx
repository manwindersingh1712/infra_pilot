import { color, font } from "../lib/theme";

// HelpText renders a constant help text, with `backticked` parts as inline
// code (PROD-3). Only constant texts go through it; it never parses markup.
export function HelpText({ text }: { text: string }) {
  return (
    <>
      {text.split("`").map((part, i) =>
        i % 2 === 1 ? (
          <code key={i} style={{ fontFamily: font.mono, background: color.neutralSoft, padding: "0 4px", borderRadius: 4, overflowWrap: "anywhere" }}>
            {part}
          </code>
        ) : (
          <span key={i}>{part}</span>
        )
      )}
    </>
  );
}
