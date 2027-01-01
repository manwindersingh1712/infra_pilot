// The deployment stages the canvas says aloud (a polite live region). Pure
// module.
import { progressWord } from "./deployStage.ts";
import type { CanvasDeployment } from "./canvasStatus.ts";

// stageOf is the newest deployment and its stage in one or two words; null for
// a service without deployments or with only a stopped one.
export function stageOf(deployments: CanvasDeployment[]): { id: string; word: string; running: boolean } | null {
  let newest: CanvasDeployment | null = null;
  for (const d of deployments) if (!newest || Date.parse(d.createdAt) > Date.parse(newest.createdAt)) newest = d;
  if (!newest) return null;
  const word = progressWord(newest);
  if (word) return { id: newest.id, word: word.toLowerCase(), running: true };
  if (newest.status === "failed") return { id: newest.id, word: "deploy failed", running: false };
  return newest.status === "deployed" && !newest.stoppedAt ? { id: newest.id, word: "live", running: false } : null;
}

// StageNews answers what is new since the last look, each stage of a
// deployment once. The first look, and a service seen for the first time, are
// not news, unless that service deploys already (it was just created).
export class StageNews {
  private said: Map<string, Set<string>> | null = null;

  look(services: { id: string; name: string; deployments: CanvasDeployment[] }[]): string[] {
    const first = this.said === null;
    const said = (this.said ??= new Map());
    const news: string[] = [];
    for (const s of services) {
      const known = said.get(s.id);
      const stages = known ?? new Set<string>();
      said.set(s.id, stages);
      const stage = stageOf(s.deployments);
      if (!stage) continue;
      const key = `${stage.id}:${stage.word}`;
      if (stages.has(key)) continue;
      stages.add(key);
      if (known || (!first && stage.running)) news.push(`${s.name}: ${stage.word}`);
    }
    return news;
  }
}
