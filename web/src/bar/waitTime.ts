/** Whole seconds since the call, on the server's clock. Never negative. */
export function elapsedSeconds(
  calledAtIso: string,
  nowMs: number,
  serverOffsetMs: number,
): number {
  const elapsedMs = nowMs + serverOffsetMs - Date.parse(calledAtIso);
  if (!Number.isFinite(elapsedMs)) {
    return 0;
  }
  return Math.max(0, Math.floor(elapsedMs / 1000));
}

/** MM:SS below one hour, H:MM:SS from one hour. */
export function formatWaitTime(totalSeconds: number): string {
  const pad = (n: number) => String(n).padStart(2, "0");
  const hours = Math.floor(totalSeconds / 3600);
  const minutes = Math.floor(totalSeconds / 60) % 60;
  const seconds = totalSeconds % 60;
  return hours > 0
    ? `${hours}:${pad(minutes)}:${pad(seconds)}`
    : `${pad(minutes)}:${pad(seconds)}`;
}

export function isEscalated(
  waitSeconds: number,
  thresholdSeconds: number,
): boolean {
  return waitSeconds >= thresholdSeconds;
}
