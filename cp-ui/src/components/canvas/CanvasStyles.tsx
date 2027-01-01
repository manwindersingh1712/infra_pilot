import { color, motion, radius } from "../../lib/theme";

// The states inline styles cannot express (hover, focus, React Flow's own
// classes), on theme tokens. Rendered once, by the canvas page.
const CSS = `
.react-flow__node { border-radius: ${radius.xl}px; }
.react-flow__node-service { cursor: pointer; }
.react-flow__node-service.dragging { cursor: grabbing; }
.cp-node { background: ${color.surface}; border-color: ${color.borderStrong}; transition: background ${motion.fast}ms, border-color ${motion.fast}ms; }
.react-flow__node:hover .cp-node { background: ${color.surfaceRaised}; }
.react-flow__node.selected .cp-node { border-color: ${color.accent}; outline: 1px solid ${color.accent}; }
.cp-handle.react-flow__handle { width: 8px; height: 8px; min-width: 0; min-height: 0; border: 2px solid ${color.canvas}; box-sizing: content-box; background: ${color.accent}; opacity: 0; transition: opacity ${motion.fast}ms; }
.cp-handle.react-flow__handle::after { content: ""; position: absolute; inset: -10px; border-radius: 50%; }
.react-flow__node:hover .cp-handle, .react-flow__node:focus-visible .cp-handle, .cp-node[data-connecting] .cp-handle { opacity: 1; }
.react-flow__edge:focus-visible { outline: none !important; }
.react-flow__edge:focus-visible .cp-edge { stroke: ${color.accent}; stroke-width: 2.6; }
.cp-edge { transition: stroke ${motion.fast}ms; }
.cp-control:not(:first-child) { border-top: 1px solid ${color.border} !important; }
.cp-new-row { background: transparent; }
.cp-new-row:hover, .cp-new-row:focus-visible, .cp-new-row[data-active] { background: ${color.neutralSoft}; }
`;

export function CanvasStyles() {
  return <style>{CSS}</style>;
}
