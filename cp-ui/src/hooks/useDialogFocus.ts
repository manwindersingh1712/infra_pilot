import { useEffect, useRef, type KeyboardEvent, type RefObject } from "react";

const FOCUSABLE = 'a[href], button:not([disabled]), input:not([disabled]), select:not([disabled]), textarea:not([disabled]), [tabindex]:not([tabindex="-1"])';

// useDialogFocus gives a modal surface (dialog, side panel) the keyboard
// behaviour of the WAI-ARIA dialog pattern: on open, focus moves into it
// (the element with data-autofocus, else the first focusable one); Tab and
// Shift+Tab stay inside; Escape calls onClose; on close, focus returns to
// the element that had it before (or, when that element is gone, the first
// focusable element of the modal that held it). A nested modal (an element with
// aria-modal="true" inside this one) handles its own keys: this handler
// ignores keys while one is open.
export function useDialogFocus(ref: RefObject<HTMLElement | null>, open: boolean, onClose: () => void) {
  const returnTo = useRef<HTMLElement | null>(null);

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
    return () => {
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
    if (!el || !open) return;
    if (el.querySelector('[aria-modal="true"]')) return;
    if (e.key === "Escape") {
      e.stopPropagation();
      onClose();
      return;
    }
    if (e.key !== "Tab") return;
    const items = Array.from(el.querySelectorAll<HTMLElement>(FOCUSABLE)).filter((n) => n.offsetParent !== null || n === document.activeElement);
    if (items.length === 0) return;
    const firstItem = items[0];
    const lastItem = items[items.length - 1];
    if (e.shiftKey && document.activeElement === firstItem) {
      e.preventDefault();
      lastItem.focus();
    } else if (!e.shiftKey && document.activeElement === lastItem) {
      e.preventDefault();
      firstItem.focus();
    }
  };
}

// refocusInside moves focus to the first focusable element of container when
// focus is no longer inside it (the focused element was removed, e.g. a
// deleted row's button, and focus fell to <body>). P2-7 fix round, STAFF-6.
export function refocusInside(container: HTMLElement | null) {
  if (!container || !document.contains(container) || container.contains(document.activeElement)) return;
  (container.querySelector<HTMLElement>(FOCUSABLE) ?? container).focus({ preventScroll: true });
}
