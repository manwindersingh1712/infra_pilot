import { useEffect, useRef, type KeyboardEvent, type RefObject } from "react";

const FOCUSABLE = 'a[href], button:not([disabled]), input:not([disabled]), select:not([disabled]), textarea:not([disabled]), [tabindex]:not([tabindex="-1"])';

// The open modals, oldest first. Only the last one (the topmost) reacts to
// Tab and Escape, also when a modal is a sibling of another in the DOM (the
// delete dialog next to the service panel) instead of nested in it.
const openModals: HTMLElement[] = [];

type DialogKey = Pick<globalThis.KeyboardEvent, "key" | "shiftKey" | "repeat" | "preventDefault" | "stopPropagation">;

// useDialogFocus gives a modal surface (dialog, side panel) the keyboard
// behaviour of the WAI-ARIA dialog pattern: on open, focus moves into it
// (the element with data-autofocus, else the first focusable one); Tab and
// Shift+Tab stay inside; Escape calls onClose; on close, focus returns to
// the element that had it before (or, when that element is gone, the first
// focusable element of the modal that held it). While another modal is open
// on top, this one ignores its keys.
//
// Keys pressed while focus is on <body> (the focused element went away) or in
// a modal below never reach the topmost modal's own onKeyDown, so a document
// listener handles them: Tab brings focus back in, Escape closes the topmost
// modal only. Before, Tab walked into the page behind and Escape closed the
// panel under the dialog together with it (walk VER-1). Focus in other
// surfaces (the canvas suggestion card, a toast) is left alone.
export function useDialogFocus(ref: RefObject<HTMLElement | null>, open: boolean, onClose: () => void) {
  const returnTo = useRef<HTMLElement | null>(null);

  function handleKey(el: HTMLElement, e: DialogKey) {
    if (e.key === "Escape") {
      e.stopPropagation();
      // A held Escape repeats: it closes one layer, not the one below too.
      if (!e.repeat) onClose();
      return;
    }
    if (e.key !== "Tab") return;
    const active = document.activeElement;
    const items = Array.from(el.querySelectorAll<HTMLElement>(FOCUSABLE)).filter((n) => n.offsetParent !== null || n === active);
    const first = items[0] ?? el;
    const last = items[items.length - 1] ?? el;
    // Focus on the container itself (a click on its text) counts as an edge:
    // Shift+Tab from there would leave the dialog.
    const outside = active === el || !el.contains(active);
    if (e.shiftKey && (outside || active === first)) {
      e.preventDefault();
      last.focus();
    } else if (!e.shiftKey && (outside || active === last)) {
      e.preventDefault();
      first.focus();
    }
  }

  const latestKey = useRef(handleKey);
  useEffect(() => {
    latestKey.current = handleKey;
  });

  useEffect(() => {
    if (!open) return;
    returnTo.current = document.activeElement instanceof HTMLElement ? document.activeElement : null;
    // The modal that holds the opener (e.g. the shared-variables dialog
    // around a row's Delete button): focus goes back into it when the
    // opener itself is gone after the close (P2-7 fix round, STAFF-6).
    const outer = returnTo.current?.closest<HTMLElement>('[aria-modal="true"]') ?? null;
    const el = ref.current;
    const first = el?.querySelector<HTMLElement>("[data-autofocus]") ?? el?.querySelector<HTMLElement>(FOCUSABLE);
    first?.focus({ preventScroll: true });

    function onStrayKey(e: globalThis.KeyboardEvent) {
      if (!el || openModals[openModals.length - 1] !== el || !(e.target instanceof Node) || el.contains(e.target)) return;
      const target = e.target;
      const stray = target === document.body || target === document.documentElement || openModals.some((m) => m.contains(target));
      if (!stray || (e.key !== "Tab" && e.key !== "Escape")) return;
      e.stopPropagation();
      latestKey.current(el, e);
    }
    if (el) openModals.push(el);
    document.addEventListener("keydown", onStrayKey, true);
    return () => {
      document.removeEventListener("keydown", onStrayKey, true);
      const at = el ? openModals.lastIndexOf(el) : -1;
      if (at >= 0) openModals.splice(at, 1);
      const back = returnTo.current;
      if (back && document.contains(back)) {
        back.focus({ preventScroll: true });
        return;
      }
      if (outer && outer !== el && document.contains(outer)) {
        (outer.querySelector<HTMLElement>(FOCUSABLE) ?? outer).focus({ preventScroll: true });
      }
    };
  }, [open, ref]);

  return function onKeyDown(e: KeyboardEvent<HTMLElement>) {
    const el = ref.current;
    if (!el || !open || openModals[openModals.length - 1] !== el) return;
    handleKey(el, { key: e.key, shiftKey: e.shiftKey, repeat: e.repeat, preventDefault: () => e.preventDefault(), stopPropagation: () => e.stopPropagation() });
  };
}

// refocusInside moves focus to the first focusable element of container when
// focus is no longer inside it (the focused element was removed, e.g. a
// deleted row's button, and focus fell to <body>). P2-7 fix round, STAFF-6.
export function refocusInside(container: HTMLElement | null) {
  if (!container || !document.contains(container) || container.contains(document.activeElement)) return;
  (container.querySelector<HTMLElement>(FOCUSABLE) ?? container).focus({ preventScroll: true });
}
