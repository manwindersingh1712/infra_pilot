// The deployment stages, and a live container that stops or comes back, that
// the canvas says aloud (a polite live region). Pure
// module.
import { downState } from "./containerState.ts";
import { progressWord } from "./deployStage.ts";
import type { CanvasDeployment } from "./canvasStatus.ts";
import { pickConnectionDeployment } from "./serviceActions.ts";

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

const DOWN_WORDS = { stopped: "stopped", crashed: "crashed", missing: "not running" } as const;

// StageNews answers what is new since the last look, each stage of a
// deployment once. The first look, and a service seen for the first time, are
// not news, unless that service deploys already (it was just created).
// A container is news when it goes down and when it runs again after that; a
// restart loop, or a state that is not known for a while, says nothing.
export class StageNews {
  private said: Map<string, Set<string>> | null = null;

  // The services said (or first seen) to be down: deployment and word.
  private down = new Map<string, string>();

  private containerNews(id: string, deployments: CanvasDeployment[], seen: boolean): string | null {
    const live = pickConnectionDeployment(deployments);
    if (!live) {
      this.down.delete(id);
      return null;
    }
    const before = this.down.get(id);
    const down = downState(live);
    if (down && down !== "restarting") {
      const word = DOWN_WORDS[down];
      const key = `${live.id}:${word}`;
      if (before === key) return null;
      this.down.set(id, key);
      return seen ? word : null;
    }
    if (before === undefined || live.containerState !== "running") return null;
    this.down.delete(id);
    // A new deployment says "live" itself.
    return before.startsWith(`${live.id}:`) ? "online" : null;
  }

  look(services: { id: string; name: string; deployments: CanvasDeployment[] }[]): string[] {
    const first = this.said === null;
    const said = (this.said ??= new Map());
    const news: string[] = [];
    for (const s of services) {
      const known = said.get(s.id);
      const stages = known ?? new Set<string>();
      said.set(s.id, stages);
      const container = this.containerNews(s.id, s.deployments, known !== undefined);
      if (container) news.push(`${s.name}: ${container}`);
      const stage = stageOf(s.deployments);
      if (!stage) continue;
      const key = `${stage.id}:${stage.word}`;
      if (stages.has(key)) continue;
      stages.add(key);
      // Down by the time it is first seen. this.down may still be about the
      // deployment before this one, until the new container is observed.
      if (stage.word === "live" && this.down.get(s.id)?.startsWith(`${stage.id}:`)) continue;
      if (known || (!first && stage.running)) news.push(`${s.name}: ${stage.word}`);
    }
    return news;
  }
}
