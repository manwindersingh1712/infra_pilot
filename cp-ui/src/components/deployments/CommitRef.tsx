import { shortSha } from "../../lib/github";
import { color, font, fontSize, weight } from "../../lib/theme";

// CommitRef is a deployment's title and, for a push, the commit's first line
// under it. title comes from deploymentHeading ("main · a1b2c3d"); the commit
// in it links to GitHub when commitUrl is known.
export function CommitRef({ title, sha, commitUrl, message }: { title: string; sha: string; commitUrl: string | null; message: string | null }) {
  const short = shortSha(sha);
  const at = short ? title.lastIndexOf(short) : -1;
  return (
    <>
      <span style={{ display: "block", overflow: "hidden", textOverflow: "ellipsis", whiteSpace: "nowrap" }} title={title}>
        {at < 0 ? title : (
          <>
            {title.slice(0, at)}
            {commitUrl ? (
              <a href={commitUrl} target="_blank" rel="noopener noreferrer" data-testid="commit-link" aria-label={`Commit ${short} on GitHub (opens in a new tab)`} style={{ fontFamily: font.mono, fontSize: fontSize.md, color: color.accentText }}>{short}</a>
            ) : (
              <span style={{ fontFamily: font.mono, fontSize: fontSize.md }}>{short}</span>
            )}
          </>
        )}
      </span>
      {message && (
        <span data-testid="commit-message" title={message} style={{ display: "block", fontSize: fontSize.md, fontWeight: weight.regular, color: color.textMuted, overflow: "hidden", textOverflow: "ellipsis", whiteSpace: "nowrap" }}>{message}</span>
      )}
    </>
  );
}
