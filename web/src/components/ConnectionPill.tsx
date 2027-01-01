import { useI18n } from "../i18n/I18nProvider";
import type { StreamStatus } from "../realtime/useVenueStream";

export function ConnectionPill({ status }: { status: StreamStatus }) {
  const { t } = useI18n();
  const color = status === "live" ? "var(--f-sage)" : "var(--f-amber)";
  return (
    <span
      role="status"
      className="inline-flex min-h-[32px] items-center gap-2 rounded-full border px-3 text-sm font-medium"
      style={{ borderColor: "var(--f-border)", color }}
    >
      <span
        aria-hidden="true"
        className="inline-block h-2.5 w-2.5 rounded-full"
        style={{ backgroundColor: color }}
      />
      {t(
        status === "live"
          ? "common.live"
          : status === "connecting"
            ? "common.connecting"
            : "common.reconnecting",
      )}
    </span>
  );
}
