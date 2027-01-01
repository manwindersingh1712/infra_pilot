import { useEffect, useState, type ReactNode } from "react";

// Delayed shows its children after 200 ms, so a fast answer never flashes a
// skeleton (redesign spec 8.13).
export function Delayed({ children }: { children: ReactNode }) {
  const [show, setShow] = useState(false);
  useEffect(() => {
    const t = setTimeout(() => setShow(true), 200);
    return () => clearTimeout(t);
  }, []);
  return show ? <>{children}</> : null;
}
