// isImeKey says whether a keydown belongs to an input method composition
// (Japanese, Chinese, …): Escape, Enter and Tab then act on the composition,
// not on the dialog or field. keyCode 229 covers browsers that end the
// composition before the keydown (Safari). In React pass e.nativeEvent.
export function isImeKey(e: { isComposing: boolean; keyCode: number }): boolean {
  return e.isComposing || e.keyCode === 229;
}
