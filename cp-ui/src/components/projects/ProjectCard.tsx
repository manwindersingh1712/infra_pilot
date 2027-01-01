import { useEffect, useRef, useState } from "react";
import { Link } from "react-router-dom";
import { cardSummary, type CanvasPreview, type MiniStatus, type PreviewLoader, type Project } from "../../lib/projectsView";
import { color, fontSize, motion, radius, weight } from "../../lib/theme";
import { CanvasMiniature } from "./CanvasMiniature";

// ProjectCard is one link to the project. Its miniature is asked for when the
// card comes into view.
export function ProjectCard({ project, loader, states }: { project: Project; loader: PreviewLoader; states: Map<string, MiniStatus> }) {
  const ref = useRef<HTMLAnchorElement>(null);
  const [canvas, setCanvas] = useState<CanvasPreview | null>(null);
  const [hovered, setHovered] = useState(false);

  useEffect(() => {
    let live = true;
    const seen = new IntersectionObserver((entries) => {
      if (!entries.some((e) => e.isIntersecting)) return;
      seen.disconnect();
      void loader.load(project.id).then((c) => live && setCanvas(c));
    });
    if (ref.current) seen.observe(ref.current);
    return () => {
      live = false;
      seen.disconnect();
    };
  }, [loader, project.id]);

  return (
    <Link
      ref={ref}
      to={`/projects/${project.id}`}
      onMouseEnter={() => setHovered(true)}
      onMouseLeave={() => setHovered(false)}
      style={{
        display: "block", overflow: "hidden", textDecoration: "none", color: color.text, background: hovered ? color.surfaceRaised : color.surface,
        border: `1px solid ${hovered ? color.borderInput : color.borderStrong}`, borderRadius: radius.xl,
        transition: `border-color ${motion.fast}ms, background ${motion.fast}ms`,
      }}
    >
      <CanvasMiniature canvas={canvas} states={states} />
      <div style={{ padding: "14px 16px 15px", borderTop: `1px solid ${color.border}` }}>
        <h2 title={project.name} style={{ margin: 0, fontSize: fontSize.base, fontWeight: weight.semibold, overflow: "hidden", textOverflow: "ellipsis", whiteSpace: "nowrap" }}>
          {project.name}
        </h2>
        <p style={{ margin: "3px 0 0", fontSize: fontSize.md, color: color.textMuted }}>{cardSummary(canvas, states, project.createdAt)}</p>
      </div>
    </Link>
  );
}
