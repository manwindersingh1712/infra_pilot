# UI redesign Wave 1, worker C (configuration) record (2027-01-01)

Commit `a406b50` "feat(ui): redesign configuration", branch `worktree-agent-a39ae255d1feb771d`, on `go-migration` `cb42acc`.

## Built
- Variables and Shared variables: count, Raw editor, New variable (Escape closes), 44 px rows with a menu, delete confirms, names of the provided variables, skeleton and error with Retry. Shared rows in `settings/VariableRows`.
- Connect: same content and rules on the new tokens.
- Settings: sticky section menu (a Select under 680 px), change bar, Cmd/Ctrl+S, danger zone for every type and after a failed load, `onDirtyChange`. Source is its own component with a slot for a source card.
- DetectCard, ConvertBanner, HelpText on tokens.

## Deviations
1. Connect's variable rows keep their own text buttons ("Copy" = reference, "Copy value"): `CopyButton` cannot have a visible label and a different accessible name. Host, local address and command use it.
2. A resolved reference that is visible no longer repeats itself on a line below; masked values and unknown references still show the line.
3. The add form stays open after Add, for the next variable.
4. Settings fields use Input/Select/Textarea, not `Field` (it has no test id for the error). They always pass `borderColor`, because `Input` mixes `border` and a conditional `borderColor`, which React warns about.

## Requests (Wave 0 files)
- `Input`/`Textarea`/`Select`: always set `borderColor`, or use the full `border`, when `invalid` changes.
- `CopyButton`: an optional `ariaLabel`.

## Verification
Own vite (5203) and mocked API (8203), headless Chrome, StrictMode. 69/69 scripted checks with normal motion, 70/70 with reduced motion (a composing Enter was added in between): requests per Show, no secret in an attribute, focus after each action, 409 rename, field error, file locks, Delete for 8 services with and without a load failure. No console errors. Screenshots at 1280, 1440 and 1920 px.
Not checked: a screen reader, Firefox, Safari, 200 % zoom itself (an 800 px window was, as the closest), the unsaved-changes prompt (worker D).
