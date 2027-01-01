import { useEffect } from "react";

/**
 * Keeps the screen on while mounted, where the browser supports it. The
 * browser drops the lock when the page is hidden, so it is requested again.
 */
export function useWakeLock() {
  useEffect(() => {
    let disposed = false;
    let acquiring = false;
    let lock: WakeLockSentinel | null = null;

    async function acquire() {
      if (
        acquiring ||
        !("wakeLock" in navigator) ||
        document.visibilityState !== "visible" ||
        (lock && !lock.released)
      ) {
        return;
      }
      acquiring = true;
      try {
        const acquired = await navigator.wakeLock.request("screen");
        if (disposed || document.visibilityState !== "visible") {
          await acquired.release();
          return;
        }
        lock = acquired;
      } catch {
        // Refused, for example in battery saver mode. The queue still works.
      } finally {
        acquiring = false;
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
