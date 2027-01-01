import { useCallback, useEffect, useRef, useState } from "react";
import { ApiError, fetchBarQueue, type BarQueueDTO } from "../api/client";
import { Button } from "../components/Button";
import { ErrorAlert } from "../components/ErrorAlert";
import { TopBar } from "../components/TopBar";
import { useI18n } from "../i18n/I18nProvider";
import { clockOffsetMs } from "../realtime/useVenueStream";
import { BarSetup } from "./BarSetup";
import { LiveQueue } from "./LiveQueue";

const LOAD_TIMEOUT_MS = 10_000;
const AUTO_RETRY_MS = 5_000;

type ScreenState =
  | { kind: "loading" }
  | { kind: "error" }
  | { kind: "unpaired"; disconnected: boolean }
  | { kind: "live"; queue: BarQueueDTO; offsetMs: number };

export function BarScreenPage() {
  const { t } = useI18n();
  const [state, setState] = useState<ScreenState>({ kind: "loading" });
  const [retrying, setRetrying] = useState(false);
  const latestRequest = useRef(0);
  const activeAbort = useRef<AbortController | null>(null);

  const load = useCallback(async () => {
    const request = ++latestRequest.current;
    activeAbort.current?.abort();
    const abort = new AbortController();
    activeAbort.current = abort;
    const timer = setTimeout(() => abort.abort(), LOAD_TIMEOUT_MS);
    let next: ScreenState;
    try {
      const queue = await fetchBarQueue(abort.signal);
      next = { kind: "live", queue, offsetMs: clockOffsetMs(queue.server_time) };
    } catch (err) {
      // Only a 401 proves that the screen is not paired.
      next =
        err instanceof ApiError && err.status === 401
          ? { kind: "unpaired", disconnected: false }
          : { kind: "error" };
    } finally {
      clearTimeout(timer);
      if (activeAbort.current === abort) {
        activeAbort.current = null;
      }
    }
    if (request === latestRequest.current) {
      setState(next);
    }
  }, []);

  useEffect(() => {
    void load();
    return () => {
      latestRequest.current++;
      activeAbort.current?.abort();
      activeAbort.current = null;
    };
  }, [load]);

  // Nobody may be near the tablet when the server comes back. Each failure
  // sets a new state object, which schedules the next attempt.
  useEffect(() => {
    if (state.kind !== "error") {
      return;
    }
    const timer = setTimeout(() => void load(), AUTO_RETRY_MS);
    return () => clearTimeout(timer);
  }, [state, load]);

  async function handleRetry() {
    setRetrying(true);
    await load();
    setRetrying(false);
  }

  switch (state.kind) {
    case "live":
      return (
        <LiveQueue
          initial={state.queue}
          initialOffsetMs={state.offsetMs}
          onUnauthorized={() =>
            setState({ kind: "unpaired", disconnected: true })
          }
        />
      );
    case "unpaired":
      return (
        <BarSetup
          disconnected={state.disconnected}
          onPaired={() => {
            setState({ kind: "loading" });
            void load();
          }}
        />
      );
    case "error":
      return (
        <div className="flex min-h-screen flex-col">
          <TopBar badge={t("bar.badge")} />
          <main className="flex flex-1 items-center justify-center px-4 py-10">
            <div className="w-full max-w-md space-y-4">
              <ErrorAlert message={t("bar.loadError")} />
              <Button
                variant="primary"
                onClick={handleRetry}
                disabled={retrying}
                className="min-h-[52px] w-full text-base"
              >
                {retrying ? t("common.loading") : t("common.retry")}
              </Button>
            </div>
          </main>
        </div>
      );
    case "loading":
      return (
        <div className="flex min-h-screen items-center justify-center">
          <p className="text-sm font-medium" style={{ color: "var(--f-muted)" }}>
            {t("common.loading")}
          </p>
        </div>
      );
  }
}
