import { useEffect, useRef, useState } from "react";
import type { QueueSnapshotDTO } from "../api/client";

// Reconnect rules from architecture.md §7, verified on real devices in F-02.
export const CONNECT_TIMEOUT_MS = 5_000;
export const WATCHDOG_MS = 45_000;
const WATCHDOG_CHECK_MS = 1_000;
const BACKOFF_MIN_MS = 500;
const BACKOFF_MAX_MS = 4_000;
const PROBE_TIMEOUT_MS = 5_000;
const FAILURES_BEFORE_PROBE = 2;

export type StreamStatus = "connecting" | "live" | "reconnecting";

export interface VenueStream {
  status: StreamStatus;
  /** The latest full queue. It is kept while reconnecting. */
  snapshot: QueueSnapshotDTO | null;
  /** Server clock minus this device's clock. */
  serverOffsetMs: number;
}

interface VenueStreamOptions {
  streamUrl: string;
  /**
   * EventSource hides the HTTP status, so this URL tells a revoked session
   * (401) from a server or network failure.
   */
  probeUrl: string;
  enabled: boolean;
  /** Should lead to the hook being disabled or unmounted. */
  onUnauthorized: () => void;
}

const INITIAL: VenueStream = {
  status: "connecting",
  snapshot: null,
  serverOffsetMs: 0,
};

export function clockOffsetMs(serverTime: string): number {
  const parsed = Date.parse(serverTime);
  return Number.isFinite(parsed) ? parsed - Date.now() : 0;
}

function backoffMs(attempt: number): number {
  const base = Math.min(BACKOFF_MAX_MS, BACKOFF_MIN_MS * 2 ** attempt);
  const high = Math.min(BACKOFF_MAX_MS, base * 1.3);
  const low = Math.min(base, BACKOFF_MAX_MS * 0.75);
  return low + Math.random() * (high - low);
}

/** Keeps a venue's queue stream open and recovers it from every failure. */
export function useVenueStream({
  streamUrl,
  probeUrl,
  enabled,
  onUnauthorized,
}: VenueStreamOptions): VenueStream {
  const [state, setState] = useState<VenueStream>(INITIAL);
  const onUnauthorizedRef = useRef(onUnauthorized);
  useEffect(() => {
    onUnauthorizedRef.current = onUnauthorized;
  }, [onUnauthorized]);

  useEffect(() => {
    if (!enabled) {
      return;
    }
    setState(INITIAL);

    let disposed = false;
    let source: EventSource | null = null; // null while waiting to retry
    let live = false; // the current source has delivered a queue
    let failures = 0; // failed attempts since the stream was last live
    let lastEventAt = 0;
    let probing = false;
    let probeAbort: AbortController | null = null;
    let probeTimer: ReturnType<typeof setTimeout> | undefined;
    let connectTimer: ReturnType<typeof setTimeout> | undefined;
    let retryTimer: ReturnType<typeof setTimeout> | undefined;

    function closeSource() {
      clearTimeout(connectTimer);
      clearTimeout(retryTimer);
      source?.close();
      source = null;
      live = false;
    }

    function connect() {
      closeSource();
      const es = new EventSource(streamUrl);
      source = es;
      // A proxy can hold the request while no server is healthy, without an
      // error, so give up on a silent attempt.
      connectTimer = setTimeout(fail, CONNECT_TIMEOUT_MS);
      // Always replace the EventSource, even when it would retry by itself: a
      // non-200 response closes it for good.
      es.onerror = () => {
        if (source === es) {
          fail();
        }
      };
      es.addEventListener("queue", (event) => {
        if (source !== es) {
          return;
        }
        let snapshot: QueueSnapshotDTO;
        try {
          snapshot = JSON.parse(event.data) as QueueSnapshotDTO;
        } catch {
          fail();
          return;
        }
        clearTimeout(connectTimer);
        live = true;
        failures = 0;
        lastEventAt = Date.now();
        setState({
          status: "live",
          snapshot,
          serverOffsetMs: clockOffsetMs(snapshot.server_time),
        });
      });
      es.addEventListener("ping", (event) => {
        if (source !== es) {
          return;
        }
        let ping: { server_time: string };
        try {
          ping = JSON.parse(event.data) as { server_time: string };
        } catch {
          fail();
          return;
        }
        lastEventAt = Date.now();
        const serverOffsetMs = clockOffsetMs(ping.server_time);
        setState((prev) => ({ ...prev, serverOffsetMs }));
      });
    }

    function markLost() {
      closeSource();
      setState((prev) => ({ ...prev, status: "reconnecting" }));
    }

    function fail() {
      const wasLive = live;
      markLost();
      retryTimer = setTimeout(connect, backoffMs(failures));
      failures++;
      // A revoked session ends a live stream at once, so check without delay.
      if (wasLive || failures >= FAILURES_BEFORE_PROBE) {
        void probe();
      }
    }

    function reconnectNow() {
      markLost();
      failures = 0;
      connect();
    }

    async function probe() {
      if (probing) {
        return;
      }
      probing = true;
      const abort = new AbortController();
      probeAbort = abort;
      probeTimer = setTimeout(() => abort.abort(), PROBE_TIMEOUT_MS);
      let unauthorized = false;
      try {
        const resp = await fetch(probeUrl, {
          credentials: "same-origin",
          cache: "no-store",
          signal: abort.signal,
        });
        unauthorized = resp.status === 401;
      } catch {
        // Unreachable or timed out: keep reconnecting.
      } finally {
        clearTimeout(probeTimer);
        if (probeAbort === abort) {
          probeAbort = null;
        }
        probing = false;
      }
      if (unauthorized && !disposed && !live) {
        onUnauthorizedRef.current();
      }
    }

    // Uses wall-clock time, so it also fires right after a frozen tab resumes.
    const watchdog = setInterval(() => {
      if (live && Date.now() - lastEventAt > WATCHDOG_MS) {
        reconnectNow();
      }
    }, WATCHDOG_CHECK_MS);

    // After sleep the old connection can look open but be dead.
    function handleVisibility() {
      if (document.visibilityState === "visible") {
        reconnectNow();
      }
    }
    document.addEventListener("visibilitychange", handleVisibility);
    window.addEventListener("online", reconnectNow);

    connect();
    return () => {
      disposed = true;
      closeSource();
      clearTimeout(probeTimer);
      probeAbort?.abort();
      probeAbort = null;
      clearInterval(watchdog);
      document.removeEventListener("visibilitychange", handleVisibility);
      window.removeEventListener("online", reconnectNow);
    };
  }, [enabled, streamUrl, probeUrl]);

  return state;
}
