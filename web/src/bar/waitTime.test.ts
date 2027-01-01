import { describe, expect, it } from "vitest";
import { elapsedSeconds, formatWaitTime, isEscalated } from "./waitTime";

describe("wait time", () => {
  const now = Date.parse("2026-12-31T20:00:00.000Z");

  it("measures elapsed time on the server clock", () => {
    expect(elapsedSeconds("2026-12-31T19:59:30.500Z", now, 0)).toBe(29);
    // This device is 60 s behind the server.
    expect(elapsedSeconds("2026-12-31T20:00:30.000Z", now, 60_000)).toBe(30);
  });

  it("never shows a negative wait", () => {
    expect(elapsedSeconds("2026-12-31T20:00:05.000Z", now, 0)).toBe(0);
    expect(formatWaitTime(0)).toBe("00:00");
  });

  it.each([
    [9, "00:09"],
    [65, "01:05"],
    [3599, "59:59"],
    [3600, "1:00:00"],
    [36_065, "10:01:05"],
  ])("formats %i seconds as %s", (seconds, want) => {
    expect(formatWaitTime(seconds)).toBe(want);
  });

  it("escalates exactly at the threshold", () => {
    expect(isEscalated(299, 300)).toBe(false);
    expect(isEscalated(300, 300)).toBe(true);
  });
});
