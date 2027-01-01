import { control, fontSize, radius, weight, type ButtonVariant } from "../../lib/theme";

// buttonLinkProps makes a react-router <Link> look like a Button, for
// actions that navigate: <Link to="/projects" {...buttonLinkProps("secondary")}>.
export function buttonLinkProps(variant: ButtonVariant = "secondary", size: "md" | "lg" = "md") {
  return {
    className: `cp-btn cp-btn--${variant}`,
    style: {
      height: control[size], padding: size === "lg" ? "0 18px" : "0 12px", gap: 8, borderRadius: radius.lg, lineHeight: 1,
      fontSize: size === "lg" ? fontSize.base : fontSize.md, fontWeight: variant === "primary" ? weight.semibold : weight.medium,
    },
  };
}
