import { Link } from "react-router-dom";
import type { DeploymentDetails } from "../../lib/api";
import { cardStatus, isInProgress } from "../../lib/deployStage";
import { deploymentHeading } from "../../lib/deploymentLabel";
import { color, fontSize, radius, weight } from "../../lib/theme";
import { ChevronRightIcon } from "../brand/icons";
import { DeploymentTime } from "../deployments/DeploymentParts";
import { StatusBadge } from "../StatusBadge";
import { TypeIcon } from "../TypeIcon";
import { Spinner } from "../ui/Button";

// SharedDeploymentList links to the deployments that were shared on their own.
export function SharedDeploymentList({ deployments, projectName }: { deployments: DeploymentDetails[]; projectName: (id: string) => string | undefined }) {
  return (
    <ul aria-label="Deployments shared with you" style={{ listStyle: "none", margin: 0, padding: 0, display: "grid", gap: 10 }}>
      {deployments.map((d) => {
        const status = cardStatus(d);
        const place = projectName(d.service.projectId);
        return (
          <li key={d.id}>
            <Link to={`/deployments/${d.id}`} data-testid="shared-deployment" className="cp-card-link" style={{ display: "flex", alignItems: "center", gap: 14, padding: "12px 16px", borderRadius: radius.card, textDecoration: "none", color: color.text, textAlign: "left" }}>
              <TypeIcon type={d.service.serviceType} size={24} />
              <span style={{ flex: 1, minWidth: 0 }}>
                <span style={{ display: "block", fontSize: fontSize.base, fontWeight: weight.medium, overflow: "hidden", textOverflow: "ellipsis", whiteSpace: "nowrap" }}>{d.service.name} · {d.commitMessage || deploymentHeading(d, d.service.serviceType)}</span>
                <span style={{ display: "block", fontSize: fontSize.sm, color: color.textSubtle }}>{place && `${place} · `}<DeploymentTime deployment={d} /></span>
              </span>
              <StatusBadge tone={status.tone} label={status.label} icon={isInProgress(d.status) ? <Spinner size={11} /> : undefined} />
              <ChevronRightIcon size={16} />
            </Link>
          </li>
        );
      })}
    </ul>
  );
}
