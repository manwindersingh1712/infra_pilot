import type { ComponentProps, ElementType, ReactNode } from "react";
import { color, radius } from "../../lib/theme";

const EDGE = { neutral: color.border, info: color.infoBorder, success: color.successBorder, danger: color.dangerBorder } as const;

interface CardProps extends ComponentProps<"div"> {
  tone?: keyof typeof EDGE;
  padding?: number | string;
  as?: ElementType;
  children: ReactNode;
}

export function Card({ tone = "neutral", padding = 16, as: Tag = "div", style, children, ...rest }: CardProps) {
  return (
    <Tag style={{ border: `1px solid ${EDGE[tone]}`, borderRadius: radius.card, background: color.surface, padding, ...style }} {...rest}>
      {children}
    </Tag>
  );
}
