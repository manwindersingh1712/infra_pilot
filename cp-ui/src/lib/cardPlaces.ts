// Where the user (or the New flow) put a card, until the server says the same.
// Pure module.

export interface Point {
  x: number;
  y: number;
}

interface Placed {
  positionX: number;
  positionY: number;
}

// CardPlaces remembers the cards that were moved. A canvas answer that may be
// older than the save, or that follows a failed save, would put them back: it
// goes through overlay first. Canvas loads are numbered from 1, in the order
// they start.
export class CardPlaces {
  // savedAt: the newest load that had started when the save was answered.
  private moved = new Map<string, { at: Point; savedAt: number | null }>();

  move(id: string, at: Point) {
    this.moved.set(id, { at, savedAt: null });
  }

  // at is the newest place of a moved card.
  at(id: string): Point | undefined {
    return this.moved.get(id)?.at;
  }

  saved(id: string, newestLoad: number) {
    const m = this.moved.get(id);
    if (m) m.savedAt = newestLoad;
  }

  // clear forgets every move: the server placed all cards anew.
  clear() {
    this.moved.clear();
  }

  // overlay answers the services of canvas load number `load`, each moved card
  // where it was put. Only a load that started after the save knows better.
  overlay<T extends Placed & { id: string }>(services: T[], load: number): T[] {
    return services.map((s) => {
      const m = this.moved.get(s.id);
      if (!m || (m.savedAt !== null && load > m.savedAt)) return s;
      return { ...s, positionX: m.at.x, positionY: m.at.y };
    });
  }
}
