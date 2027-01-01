import type { BarQueueDTO, QueueCallDTO } from "../api/client";
import { ConnectionPill } from "../components/ConnectionPill";
import { TopBar } from "../components/TopBar";
import { useI18n } from "../i18n/I18nProvider";
import { useNow } from "../realtime/useNow";
import { useVenueStream } from "../realtime/useVenueStream";
import { useWakeLock } from "./useWakeLock";
import { elapsedSeconds, formatWaitTime, isEscalated } from "./waitTime";

interface LiveQueueProps {
  initial: BarQueueDTO;
  initialOffsetMs: number;
  onUnauthorized: () => void;
}

export function LiveQueue({
  initial,
  initialOffsetMs,
  onUnauthorized,
}: LiveQueueProps) {
  const { t } = useI18n();
  const stream = useVenueStream({
    streamUrl: "/api/v1/bar/stream",
    probeUrl: "/api/v1/bar/queue",
    enabled: true,
    onUnauthorized,
  });
  useWakeLock();
  const now = useNow();

  const queue = stream.snapshot ?? initial;
  const offsetMs = stream.snapshot ? stream.serverOffsetMs : initialOffsetMs;

  return (
    <div className="flex min-h-screen flex-col">
      <TopBar
        venueName={initial.venue.name}
        badge={t("bar.badge")}
        rightSlot={
          <>
            <ConnectionPill status={stream.status} />
            <span
              className="tabular-mono text-sm font-semibold"
              style={{ color: "var(--f-muted)" }}
            >
              {t("bar.waitingCount", { count: String(queue.calls.length) })}
            </span>
          </>
        }
      />
      <main className="mx-auto flex w-full max-w-5xl flex-1 flex-col px-4 py-6 sm:px-6">
        {queue.calls.length === 0 ? (
          <p
            className="m-auto text-center text-2xl font-semibold"
            style={{ color: "var(--f-muted)" }}
          >
            {t("bar.empty")}
          </p>
        ) : (
          <ol aria-label={t("bar.queueAria")} className="space-y-3">
            {queue.calls.map((call, idx) => (
              <QueueRow
                key={call.id}
                call={call}
                rank={idx + 1}
                waitSeconds={elapsedSeconds(call.called_at, now, offsetMs)}
                thresholdSeconds={queue.escalation_threshold_seconds}
              />
            ))}
          </ol>
        )}
      </main>
    </div>
  );
}

interface QueueRowProps {
  call: QueueCallDTO;
  rank: number;
  waitSeconds: number;
  thresholdSeconds: number;
}

function QueueRow({ call, rank, waitSeconds, thresholdSeconds }: QueueRowProps) {
  const { t } = useI18n();
  const first = rank === 1;
  const urgent = isEscalated(waitSeconds, thresholdSeconds);
  const accent = urgent
    ? "var(--f-coral)"
    : first
      ? "var(--f-amber)"
      : "var(--f-border)";
  const mainText = first ? "text-3xl" : "text-xl sm:text-2xl";

  return (
    <li
      data-urgent={urgent ? "true" : undefined}
      className={`flex items-center gap-4 rounded-2xl border border-l-[6px] px-4 sm:gap-5 sm:px-6 ${first ? "py-6" : "py-4"}`}
      style={{
        backgroundColor: urgent
          ? "var(--f-coral-bg)"
          : first
            ? "var(--f-surface-elev)"
            : "var(--f-surface)",
        borderColor: urgent ? "var(--f-coral-border)" : "var(--f-border)",
        borderLeftColor: accent,
      }}
    >
      <span
        className={`tabular-mono shrink-0 rounded-xl px-3 py-1.5 font-bold ${first ? "text-xl" : "text-base"}`}
        style={{
          backgroundColor: first ? "var(--f-amber)" : "var(--f-canvas)",
          color: first ? "var(--f-on-amber)" : "var(--f-muted)",
        }}
      >
        #{rank}
      </span>

      <div className="min-w-0 flex-1">
        <div className="flex flex-wrap items-center gap-x-3 gap-y-1.5">
          <span className={`${mainText} font-bold break-words`}>
            {call.table_name}
          </span>
          {first ? <Pill color="amber" label={t("bar.nextUp")} /> : null}
          {urgent ? (
            <Pill color="coral" label={t("bar.urgent")} pulse />
          ) : first ? null : (
            <Pill color="muted" label={t("bar.waiting")} />
          )}
        </div>
        {call.description ? (
          <p
            className="mt-1 text-sm break-words sm:text-base"
            style={{ color: "var(--f-muted)" }}
          >
            {call.description}
          </p>
        ) : null}
      </div>

      <span
        className={`tabular-mono shrink-0 font-bold ${mainText}`}
        style={{ color: urgent ? "var(--f-coral)" : "var(--f-text)" }}
      >
        {formatWaitTime(waitSeconds)}
      </span>
    </li>
  );
}

function Pill({
  color,
  label,
  pulse = false,
}: {
  color: "amber" | "coral" | "muted";
  label: string;
  pulse?: boolean;
}) {
  return (
    <span
      className="inline-flex items-center gap-1.5 rounded-full px-2.5 py-0.5 text-sm font-semibold"
      style={{
        backgroundColor:
          color === "muted" ? "var(--f-canvas)" : `var(--f-${color}-bg)`,
        color: `var(--f-${color})`,
      }}
    >
      {pulse ? (
        <span
          aria-hidden="true"
          className="inline-block h-2 w-2 rounded-full motion-safe:animate-pulse"
          style={{ backgroundColor: `var(--f-${color})` }}
        />
      ) : null}
      {label}
    </span>
  );
}
