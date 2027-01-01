import { useSyncExternalStore } from "react";

const query = () => window.matchMedia("(prefers-reduced-motion: reduce)");

function subscribe(onChange: () => void) {
  const mq = query();
  mq.addEventListener("change", onChange);
  return () => mq.removeEventListener("change", onChange);
}

// usePrefersReducedMotion: index.css already shortens CSS animations, but
// that rule does not reach SVG animateMotion or the motion library. Both must
// check this hook and show the end state instead.
export function usePrefersReducedMotion(): boolean {
  return useSyncExternalStore(subscribe, () => query().matches, () => false);
}
