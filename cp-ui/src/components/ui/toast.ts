import { createContext, useContext } from "react";

export type ToastTone = "info" | "success" | "warning" | "danger";

export interface ToastOptions {
  tone?: ToastTone;
  title: string;
  detail?: string;
  action?: { label: string; onSelect: () => void };
  // 10 s for danger, 6 s for the rest, when not set.
  durationMs?: number;
}

export const ToastContext = createContext<((options: ToastOptions) => void) | null>(null);

// useToast answers toast(options). The toasts live above the router
// (App.tsx), so one shown just before a navigation stays.
export function useToast(): (options: ToastOptions) => void {
  const toast = useContext(ToastContext);
  if (!toast) throw new Error("useToast needs a ToastProvider above it");
  return toast;
}
