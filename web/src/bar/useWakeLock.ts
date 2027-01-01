import { useEffect } from "react";

/**
 * Keeps the screen on while mounted, where the browser supports it. The
 * browser drops the lock when the page is hidden, so it is requested again.
 */
export function useWakeLock() {
  useEffect(() => {
    let disposed = false;
    let lock: WakeLockSentinel | null = null;

    async function acquire() {
      if (
        !("wakeLock" in navigator) ||
        document.visibilityState !== "visible" ||
        (lock && !lock.released)
      ) {
        return;
      }
      try {
        const acquired = await navigator.wakeLock.request("screen");
        if (disposed) {
          await acquired.release();
          return;
        }
        lock = acquired;
      } catch {
        // Refused, for example in battery saver mode. The queue still works.
      }
    }

    function handleVisibility() {
      void acquire();
    }
    void acquire();
    document.addEventListener("visibilitychange", handleVisibility);
    return () => {
      disposed = true;
      document.removeEventListener("visibilitychange", handleVisibility);
      lock?.release().catch(() => {});
    };
  }, []);
}
