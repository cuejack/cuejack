// The clock of a test of a limit by time.

import { onTestFinished, vi } from "vitest";

// standingClock stops Date.now, for the Worker and its objects too (they run
// in the test's isolate), until the test ends; pass moves it on.
export function standingClock(): { now: () => number; pass: (ms: number) => void } {
  let now = Date.now();
  const spy = vi.spyOn(Date, "now").mockImplementation(() => now);
  onTestFinished(() => spy.mockRestore());
  return { now: () => now, pass: (ms) => void (now += ms) };
}
