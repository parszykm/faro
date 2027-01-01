import { useMemo, useState, type KeyboardEvent } from "react";
import type { VenueDTO } from "../api/client";
import { BarAccessSection } from "../bar-access/BarAccessSection";
import { useI18n } from "../i18n/I18nProvider";
import { LampsSection } from "../lamps/LampsSection";
import type { PairIntent } from "../lamps/pairingCode";
import { useVenueStream } from "../realtime/useVenueStream";

const TABS = [
  { id: "lamps", label: "console.tabLamps" },
  { id: "bar", label: "console.tabBarAccess" },
] as const;

type TabId = (typeof TABS)[number]["id"];

interface ConsoleTabsProps {
  venue: VenueDTO;
  pairIntent: PairIntent | null;
  onClearPairIntent: () => void;
  onUnauthorized: () => Promise<void>;
}

export function ConsoleTabs({
  venue,
  pairIntent,
  onClearPairIntent,
  onUnauthorized,
}: ConsoleTabsProps) {
  const { t } = useI18n();
  const [selected, setSelected] = useState<TabId>("lamps");
  // A lamp pairing link always opens the lamps.
  const active = pairIntent ? "lamps" : selected;

  const stream = useVenueStream({
    streamUrl: "/api/v1/venue/stream",
    probeUrl: "/api/v1/auth/me",
    enabled: true,
    onUnauthorized: () => void onUnauthorized(),
  });
  const { snapshot, serverOffsetMs, status } = stream;
  const live = useMemo(
    () => ({
      status,
      serverOffsetMs,
      thresholdSeconds: snapshot?.escalation_threshold_seconds ?? null,
      calls: snapshot
        ? new Map(snapshot.calls.map((c) => [c.lamp_id, c.called_at]))
        : null,
    }),
    [snapshot, serverOffsetMs, status],
  );

  function handleKeyDown(e: KeyboardEvent) {
    if (e.key !== "ArrowLeft" && e.key !== "ArrowRight") {
      return;
    }
    e.preventDefault();
    const step = e.key === "ArrowRight" ? 1 : TABS.length - 1;
    const index = TABS.findIndex((tab) => tab.id === active);
    const next = TABS[(index + step) % TABS.length].id;
    setSelected(next);
    document.getElementById(`tab-${next}`)?.focus();
  }

  return (
    <>
      <div
        role="tablist"
        aria-label={t("console.tabsAria")}
        className="flex gap-1 border-b"
        style={{ borderColor: "var(--f-border)" }}
      >
        {TABS.map((tab) => {
          const isActive = tab.id === active;
          return (
            <button
              key={tab.id}
              id={`tab-${tab.id}`}
              type="button"
              role="tab"
              aria-selected={isActive}
              aria-controls={`panel-${tab.id}`}
              tabIndex={isActive ? 0 : -1}
              onClick={() => setSelected(tab.id)}
              onKeyDown={handleKeyDown}
              className="-mb-px min-h-[48px] cursor-pointer border-b-2 px-4 text-sm font-semibold transition-opacity hover:opacity-85 sm:text-base"
              style={{
                borderColor: isActive ? "var(--f-amber)" : "transparent",
                color: isActive ? "var(--f-text)" : "var(--f-muted)",
              }}
            >
              {t(tab.label)}
            </button>
          );
        })}
      </div>

      <div
        id={`panel-${active}`}
        role="tabpanel"
        aria-labelledby={`tab-${active}`}
      >
        {active === "lamps" ? (
          <LampsSection
            venueId={venue.id}
            live={live}
            pairIntent={pairIntent}
            onClearPairIntent={() => {
              setSelected("lamps");
              onClearPairIntent();
            }}
            onUnauthorized={onUnauthorized}
          />
        ) : (
          <BarAccessSection onUnauthorized={onUnauthorized} />
        )}
      </div>
    </>
  );
}
