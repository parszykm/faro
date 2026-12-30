import { Link } from "react-router-dom";
import { TopBar } from "../components/TopBar";
import { useI18n } from "../i18n/I18nProvider";

export function BarPairingPage() {
  const { t } = useI18n();

  return (
    <div className="flex min-h-screen flex-col">
      <TopBar badge={t("bar.badge")} />
      <main className="flex flex-1 items-center justify-center px-4 py-10">
        <section
          className="w-full max-w-xl rounded-2xl border p-6 shadow-sm sm:p-8"
          style={{
            backgroundColor: "var(--f-surface)",
            borderColor: "var(--f-border)",
          }}
        >
          <h1 className="text-2xl font-bold tracking-tight sm:text-3xl">
            {t("bar.title")}
          </h1>
          <p
            className="mt-2 text-sm leading-relaxed sm:text-base"
            style={{ color: "var(--f-muted)" }}
          >
            {t("bar.subtitle")}
          </p>

          <ol className="mt-6 space-y-3 text-sm sm:text-base">
            {[t("bar.step1"), t("bar.step2"), t("bar.step3")].map(
              (step, idx) => (
                <li
                  key={idx}
                  className="flex items-start gap-3 rounded-xl border p-3.5"
                  style={{
                    backgroundColor: "var(--f-surface-elev)",
                    borderColor: "var(--f-border)",
                  }}
                >
                  <span
                    className="tabular-mono flex h-7 w-7 shrink-0 items-center justify-center rounded-full text-xs font-bold"
                    style={{
                      backgroundColor: "var(--f-amber-bg)",
                      color: "var(--f-amber)",
                    }}
                  >
                    #{idx + 1}
                  </span>
                  <span className="pt-0.5 leading-snug">{step}</span>
                </li>
              ),
            )}
          </ol>

          <div className="mt-6">
            <Link
              to="/login"
              className="inline-flex min-h-[44px] items-center justify-center rounded-xl border px-4 py-2.5 text-sm font-semibold transition-opacity hover:opacity-85"
              style={{
                borderColor: "var(--f-border)",
                backgroundColor: "var(--f-surface-elev)",
                color: "var(--f-amber)",
              }}
            >
              {t("bar.ownerSignIn")}
            </Link>
          </div>
        </section>
      </main>
    </div>
  );
}
