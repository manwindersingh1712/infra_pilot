import type { Star } from "./scenery";

export function makeStars(count: number, width: number, height: number, seed: number): Star[] {
  let s = seed;
  const next = () => (s = (s * 16807) % 2147483647) / 2147483647;
  return Array.from({ length: count }, () => {
    const y = next() * height;
    return { x: next() * width, y, r: 0.5 + next() * 0.9, o: 0.25 + 0.6 * next() * (1 - y / height) };
  });
}
