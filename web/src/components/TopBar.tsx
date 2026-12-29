import type { ReactNode } from "react";
import { useI18n } from "../i18n/I18nProvider";
import { useTheme } from "../theme/ThemeProvider";
import { BeaconMark } from "./BeaconMark";

interface TopBarProps {
  venueName?: string;
  badge?: string;
  rightSlot?: ReactNode;
}

export function TopBar({ venueName, badge, rightSlot }: TopBarProps) {
  const { theme, toggleTheme } = useTheme();
  const { locale, setLocale, t } = useI18n();

  return (
    <header
      className="w-full border-b"
      style={{
        backgroundColor: "var(--f-surface)",
        borderColor: "var(--f-border)",
      }}
    >
      <div className="mx-auto flex max-w-5xl flex-wrap items-center justify-between gap-3 px-4 py-3 sm:px-6">
        <div className="flex min-w-0 items-center gap-3">
          <BeaconMark size={28} />
          <div className="flex min-w-0 items-center gap-2.5">
            <span className="text-base font-semibold tracking-tight">
              {t("brand.name")}
            </span>
            {venueName ? (
              <>
                <span style={{ color: "var(--f-border)" }} aria-hidden="true">
                  /
                </span>
                <span className="truncate text-base font-semibold">
                  {venueName}
                </span>
              </>
            ) : null}
            {badge ? (
              <span
                className="rounded-full px-2.5 py-0.5 text-xs font-medium"
                style={{
                  backgroundColor: "var(--f-amber-bg)",
                  color: "var(--f-amber)",
                }}
              >
                {badge}
              </span>
            ) : null}
          </div>
        </div>

        <div className="flex items-center gap-2">
          <button
            type="button"
            onClick={() => setLocale(locale === "en" ? "pl" : "en")}
            aria-label={t("locale.toggleAria")}
            className="min-h-[44px] cursor-pointer rounded-lg border px-3 text-sm font-medium transition-opacity hover:opacity-85"
            style={{
              borderColor: "var(--f-border)",
              backgroundColor: "var(--f-surface-elev)",
              color: "var(--f-text)",
            }}
          >
            {locale.toUpperCase()}
          </button>

          <button
            type="button"
            onClick={toggleTheme}
            aria-label={t("theme.toggleAria")}
            className="min-h-[44px] cursor-pointer rounded-lg border px-3 text-sm font-medium transition-opacity hover:opacity-85"
            style={{
              borderColor: "var(--f-border)",
              backgroundColor: "var(--f-surface-elev)",
              color: "var(--f-text)",
            }}
          >
            {theme === "dark" ? t("theme.toLight") : t("theme.toDark")}
          </button>

          {rightSlot}
        </div>
      </div>
    </header>
  );
}
