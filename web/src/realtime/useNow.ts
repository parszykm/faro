import { useEffect, useReducer } from "react";

/**
 * Returns the current device time and renders again every second. The time is
 * read on every render, so data that arrives between two ticks is not compared
 * with a clock that is up to a second old.
 */
export function useNow(): number {
  const [, tick] = useReducer((n: number) => n + 1, 0);
  useEffect(() => {
    const timer = setInterval(tick, 1000);
    return () => clearInterval(timer);
  }, []);
  return Date.now();
}
