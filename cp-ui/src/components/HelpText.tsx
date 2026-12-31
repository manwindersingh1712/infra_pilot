// HelpText renders a constant help text, with `backticked` parts as inline
// code (PROD-3). Only constant texts go through it; it never parses markup.
export function HelpText({ text }: { text: string }) {
  return (
    <>
      {text.split("`").map((part, i) =>
        i % 2 === 1 ? (
          <code key={i} style={{ fontFamily: "ui-monospace, monospace", fontSize: 11, background: "rgba(255,255,255,0.06)", padding: "0 3px", borderRadius: 3 }}>
            {part}
          </code>
        ) : (
          <span key={i}>{part}</span>
        )
      )}
    </>
  );
}
