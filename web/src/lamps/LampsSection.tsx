import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { ApiError, fetchLamps, type LampDTO } from "../api/client";
import { elapsedSeconds, formatWaitTime, isEscalated } from "../bar/waitTime";
import { ConnectionPill } from "../components/ConnectionPill";
import { useI18n } from "../i18n/I18nProvider";
import { useNow } from "../realtime/useNow";
import type { StreamStatus } from "../realtime/useVenueStream";
import { PairLampDialog } from "./PairLampDialog";
import type { PairIntent } from "./pairingCode";

export interface LiveCalls {
  status: StreamStatus;
  serverOffsetMs: number;
  /** Null until the first live snapshot, like calls. */
  thresholdSeconds: number | null;
  /** Lamp id to call time. Once known, it overrides the loaded lamp list. */
  calls: ReadonlyMap<string, string> | null;
}

interface LampsSectionProps {
  venueId: string;
  live: LiveCalls;
  pairIntent: PairIntent | null;
  onClearPairIntent: () => void;
  onUnauthorized: () => Promise<void>;
}

export function LampsSection({
  venueId,
  live,
  pairIntent,
  onClearPairIntent,
  onUnauthorized,
}: LampsSectionProps) {
  const { locale, t } = useI18n();

  const [lamps, setLamps] = useState<LampDTO[]>([]);
  const [status, setStatus] = useState<"loading" | "ready" | "error">(
    "loading",
  );
  const [retrying, setRetrying] = useState(false);
  const [manualOpen, setManualOpen] = useState(false);
  const [highlightedId, setHighlightedId] = useState<string | null>(null);

  // Only the newest list request may change the list. An older response could
  // predate a pairing and drop the new lamp.
  const latestRequest = useRef(0);
  // True once the list holds a complete server response for this venue.
  const listLoaded = useRef(false);

  const loadLamps = useCallback(
    async ({ keepListOnError = false } = {}) => {
      const request = ++latestRequest.current;
      try {
        const list = await fetchLamps();
        if (request !== latestRequest.current) {
          return;
        }
        listLoaded.current = true;
        setLamps(list);
        setStatus("ready");
      } catch (err) {
        if (request !== latestRequest.current) {
          return;
        }
        if (err instanceof ApiError && err.status === 401) {
          await onUnauthorized();
          return;
        }
        if (!(keepListOnError && listLoaded.current)) {
          setStatus("error");
        }
      }
    },
    [onUnauthorized],
  );

  useEffect(() => {
    listLoaded.current = false;
    setStatus("loading");
    setHighlightedId(null);
    void loadLamps();
  }, [venueId, loadLamps]);

  const sortedLamps = useMemo(() => {
    const collator = new Intl.Collator(locale, {
      numeric: true,
      sensitivity: "base",
    });
    return [...lamps].sort((a, b) => {
      const cmp = collator.compare(a.name, b.name);
      if (cmp !== 0) {
        return cmp;
      }
      return a.id.localeCompare(b.id);
    });
  }, [lamps, locale]);

  const dialogOpen = manualOpen || pairIntent !== null;
  const initialCode = pairIntent?.code ?? "";
  const invalidLink = pairIntent?.invalidLink === true;

  function handleCloseDialog() {
    setManualOpen(false);
    if (pairIntent !== null) {
      onClearPairIntent();
    }
  }

  function handlePaired(created: LampDTO) {
    setLamps((prev) => {
      const exists = prev.some((item) => item.id === created.id);
      if (exists) {
        return prev.map((item) => (item.id === created.id ? created : item));
      }
      return [...prev, created];
    });
    // Without a complete list, showing only the new lamp would make the others
    // look gone, so wait for the reload.
    if (!listLoaded.current) {
      setStatus("loading");
    }
    void loadLamps({ keepListOnError: true });
    setHighlightedId(created.id);
    setManualOpen(false);
    if (pairIntent !== null) {
      onClearPairIntent();
    }
  }

  async function handleRetry() {
    setRetrying(true);
    try {
      await loadLamps();
    } finally {
      setRetrying(false);
    }
  }

  return (
    <section
      className="rounded-2xl border p-6 shadow-sm sm:p-8"
      style={{
        backgroundColor: "var(--f-surface)",
        borderColor: "var(--f-border)",
      }}
    >
      <div className="flex flex-wrap items-center justify-between gap-4">
        <div className="flex items-center gap-3">
          <h2 className="text-xl font-bold tracking-tight">
            {t("lamps.heading")}
          </h2>
          {status === "ready" ? (
            <span
              className="tabular-mono rounded-full px-2.5 py-0.5 text-xs font-semibold"
              style={{
                backgroundColor: "var(--f-canvas)",
                color: "var(--f-muted)",
              }}
            >
              {sortedLamps.length}
            </span>
          ) : null}
        </div>
        {live.status === "reconnecting" ? (
          <ConnectionPill status={live.status} />
        ) : null}
        <button
          type="button"
          onClick={() => setManualOpen(true)}
          className="min-h-[44px] cursor-pointer rounded-xl px-4 py-2.5 text-sm font-semibold transition-opacity hover:opacity-90"
          style={{
            backgroundColor: "var(--f-amber)",
            color: "var(--f-on-amber)",
          }}
        >
          {t("lamps.pairButton")}
        </button>
      </div>

      {status === "loading" ? (
        <p
          className="mt-6 text-sm font-medium"
          style={{ color: "var(--f-muted)" }}
        >
          {t("lamps.loading")}
        </p>
      ) : null}

      {status === "error" ? (
        <div className="mt-6 space-y-4">
          <div
            role="alert"
            className="rounded-xl border px-4 py-3 text-sm font-medium"
            style={{
              backgroundColor: "var(--f-coral-bg)",
              borderColor: "var(--f-coral-border)",
              color: "var(--f-coral)",
            }}
          >
            {t("lamps.loadError")}
          </div>
          <button
            type="button"
            onClick={handleRetry}
            disabled={retrying}
            className="min-h-[44px] cursor-pointer rounded-xl border px-4 py-2.5 text-sm font-semibold transition-opacity hover:opacity-85 disabled:opacity-60"
            style={{
              borderColor: "var(--f-border)",
              backgroundColor: "var(--f-canvas)",
              color: "var(--f-text)",
            }}
          >
            {retrying ? t("common.loading") : t("common.retry")}
          </button>
        </div>
      ) : null}

      {status === "ready" && sortedLamps.length === 0 ? (
        <div
          className="mt-6 rounded-xl border border-dashed px-5 py-8 text-center"
          style={{
            borderColor: "var(--f-border)",
            backgroundColor: "var(--f-canvas)",
          }}
        >
          <h3 className="text-base font-semibold">{t("lamps.emptyTitle")}</h3>
          <p
            className="mx-auto mt-1.5 max-w-md text-sm leading-relaxed"
            style={{ color: "var(--f-muted)" }}
          >
            {t("lamps.emptyBody")}
          </p>
        </div>
      ) : null}

      {status === "ready" && sortedLamps.length > 0 ? (
        <ul className="mt-6 divide-y" style={{ borderColor: "var(--f-border)" }}>
          {sortedLamps.map((lamp) => {
            const isHighlighted = lamp.id === highlightedId;
            return (
              <li
                key={lamp.id}
                data-highlighted={isHighlighted ? "true" : undefined}
                className="flex flex-col gap-2 py-4 first:pt-0 last:pb-0 sm:flex-row sm:items-center sm:justify-between sm:gap-4"
                style={
                  isHighlighted
                    ? {
                        backgroundColor: "var(--f-surface-elev)",
                        borderRadius: "0.75rem",
                        padding: "0.875rem 1rem",
                        margin: "0.25rem -1rem",
                        borderLeft: "4px solid var(--f-amber)",
                      }
                    : undefined
                }
              >
                <div className="min-w-0">
                  <div className="flex flex-wrap items-center gap-2">
                    <span className="text-base font-semibold break-words">
                      {lamp.name}
                    </span>
                    {isHighlighted ? (
                      <span
                        className="rounded-full px-2.5 py-0.5 text-xs font-semibold"
                        style={{
                          backgroundColor: "var(--f-amber-bg)",
                          color: "var(--f-amber)",
                        }}
                      >
                        {t("lamps.justPaired")}
                      </span>
                    ) : null}
                  </div>
                  {lamp.description ? (
                    <p
                      className="mt-0.5 text-sm break-words"
                      style={{ color: "var(--f-muted)" }}
                    >
                      {lamp.description}
                    </p>
                  ) : null}
                </div>

                <div className="flex flex-wrap items-center gap-2 sm:shrink-0">
                  <LampStatus
                    calledAt={
                      live.calls
                        ? (live.calls.get(lamp.id) ?? null)
                        : (lamp.active_call_at ?? null)
                    }
                    live={live}
                  />
                  <span
                    className="text-xs font-medium"
                    style={{ color: "var(--f-muted)" }}
                  >
                    {t("lamps.codeLabel")}
                  </span>
                  <code
                    className="tabular-mono rounded-lg border px-2.5 py-1 text-sm font-medium"
                    style={{
                      borderColor: "var(--f-border)",
                      backgroundColor: "var(--f-canvas)",
                      color: "var(--f-text)",
                    }}
                  >
                    {lamp.pairing_code}
                  </code>
                </div>
              </li>
            );
          })}
        </ul>
      ) : null}

      <PairLampDialog
        open={dialogOpen}
        initialCode={initialCode}
        invalidLink={invalidLink}
        onClose={handleCloseDialog}
        onPaired={handlePaired}
        onRefreshLamps={() => {
          void loadLamps();
        }}
        onUnauthorized={onUnauthorized}
      />
    </section>
  );
}

function LampStatus({
  calledAt,
  live,
}: {
  calledAt: string | null;
  live: LiveCalls;
}) {
  const { t } = useI18n();
  return calledAt === null ? (
    <span
      className="mr-2 rounded-full px-2.5 py-0.5 text-xs font-medium"
      style={{ backgroundColor: "var(--f-canvas)", color: "var(--f-muted)" }}
    >
      {t("lamps.statusIdle")}
    </span>
  ) : (
    <CallingStatus calledAt={calledAt} live={live} />
  );
}

// Separate, so that only lamps that are calling run a timer.
function CallingStatus({
  calledAt,
  live,
}: {
  calledAt: string;
  live: LiveCalls;
}) {
  const { t } = useI18n();
  const wait = elapsedSeconds(calledAt, useNow(), live.serverOffsetMs);
  const urgent =
    live.thresholdSeconds !== null && isEscalated(wait, live.thresholdSeconds);
  const color = urgent ? "coral" : "amber";
  return (
    <span
      className="mr-2 inline-flex items-center gap-2 rounded-full px-2.5 py-0.5 text-xs font-semibold"
      style={{
        backgroundColor: `var(--f-${color}-bg)`,
        color: `var(--f-${color})`,
      }}
    >
      {t("lamps.statusCalling")}
      <span className="tabular-mono">{formatWaitTime(wait)}</span>
    </span>
  );
}
