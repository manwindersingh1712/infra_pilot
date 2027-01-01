import type { ReactNode } from "react";

// One entry of the ⌘K palette. A command opens, creates or copies something;
// none deploys or deletes, so a mistyped Enter changes nothing that runs, and
// none carries a variable's value.
export interface Command {
  id: string;
  group: "Services" | "Create" | "Go to" | "Actions";
  label: string;
  // Other words that find it ("postgres" for PostgreSQL).
  keywords?: string[];
  hint?: string;
  icon?: ReactNode;
  run: () => void;
}

export interface CommandPaletteProps {
  open: boolean;
  commands: Command[];
  onClose: () => void;
}

// CommandPalette is mounted once, by AppShell, which owns ⌘K and the Search
// button. Redesign Wave 1 (worker B) fills it in; until a page passes
// commands, AppShell offers no way to open it. Build it on useDialogFocus
// (z.palette), and ignore keys of an input method composition (lib/ime).
export function CommandPalette(props: CommandPaletteProps) {
  void props;
  return null;
}
