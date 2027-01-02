import { Handle, Position, useConnection, type Node, type NodeProps } from "@xyflow/react";
import { TypeIcon } from "./TypeIcon";
import { VolumeIcon } from "./brand/icons";
import { CARD_HEIGHT, CARD_WIDTH, VOLUME_STRIP_HEIGHT } from "../lib/canvasLayout";
import type { NodeView } from "../lib/canvasStatus";
import { serviceTypeLabel } from "../lib/serviceActions";
import { StatusBadge } from "./StatusBadge";
import { color, fontSize, radius, shadow, weight } from "../lib/theme";

export type ServiceNodeType = Node<
  {
    name: string;
    serviceType: string;
    // null until the deployments are known.
    view: NodeView | null;
    // A managed database that has been deployed keeps its data in a volume.
    volume: boolean;
  },
  "service"
>;

const clip = { whiteSpace: "nowrap", overflow: "hidden", textOverflow: "ellipsis" } as const;

// ServiceNode is one service on the chart: icon, name, public host (or type),
// status, and the volume strip. Hover, selection and the handles are the
// cp-node classes in index.css.
export function ServiceNode({ data, isConnectable }: NodeProps<ServiceNodeType>) {
  const connecting = useConnection((c) => c.inProgress);
  const { name, serviceType, view, volume } = data;
  const second = view?.host ?? serviceTypeLabel(serviceType);
  return (
    <div
      className="cp-node"
      data-connecting={connecting || undefined}
      style={{ width: CARD_WIDTH, boxSizing: "border-box", borderWidth: 1, borderStyle: "solid", borderRadius: radius.xl, boxShadow: shadow.card, color: color.text }}
    >
      <Handle isConnectable={isConnectable} type="target" position={Position.Left} className="cp-handle" />
      <div style={{ height: CARD_HEIGHT - 2, boxSizing: "border-box", padding: "16px 16px 14px", display: "flex", flexDirection: "column", justifyContent: "space-between" }}>
        <div style={{ display: "flex", alignItems: "flex-start", gap: 12 }}>
          <TypeIcon type={serviceType} size={26} />
          <div style={{ minWidth: 0, flex: 1 }}>
            <div title={name} style={{ ...clip, fontSize: 15, fontWeight: weight.semibold, lineHeight: "20px" }}>{name}</div>
            <div title={second} style={{ ...clip, fontSize: fontSize.sm, lineHeight: "18px", color: color.textSubtle }}>{second}</div>
          </div>
        </div>
        <div style={{ height: 20, display: "flex", alignItems: "center" }}>
          {view && <StatusBadge variant="dot" tone={view.tone} label={view.label} />}
        </div>
      </div>
      {volume && (
        <div style={{ height: VOLUME_STRIP_HEIGHT, boxSizing: "border-box", display: "flex", alignItems: "center", gap: 9, padding: "0 16px", borderTop: `1px solid ${color.border}`, borderRadius: `0 0 ${radius.xl - 1}px ${radius.xl - 1}px`, background: color.canvas, color: color.textSubtle, fontSize: fontSize.sm }}>
          <VolumeIcon size={14} />
          Persistent volume
        </div>
      )}
      <Handle isConnectable={isConnectable} type="source" position={Position.Right} className="cp-handle" />
    </div>
  );
}
