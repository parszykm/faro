import { useState, type FormEvent } from "react";
import { Link } from "react-router-dom";
import { postBarPair } from "../api/client";
import { Button } from "../components/Button";
import { ErrorAlert } from "../components/ErrorAlert";
import { TopBar } from "../components/TopBar";
import { useI18n } from "../i18n/I18nProvider";
import type { MessageKey } from "../i18n/messages";
import { parsePairingCodeInput } from "../lamps/pairingCode";
import { barPairErrorKey } from "./pairErrors";

interface BarSetupProps {
  /** The session ended while the screen was in use. */
  disconnected: boolean;
  onPaired: () => void;
}

/** Shown on /bar while this device has no bar session. */
export function BarSetup({ disconnected, onPaired }: BarSetupProps) {
  const { t } = useI18n();
  const [codeInput, setCodeInput] = useState("");
  const [error, setError] = useState<MessageKey | null>(null);
  const [submitting, setSubmitting] = useState(false);

  async function handleSubmit(e: FormEvent) {
    e.preventDefault();
    const code = parsePairingCodeInput(codeInput);
    if (!code) {
      setError("barPair.errorInvalidCode");
      return;
    }
    setError(null);
    setSubmitting(true);
    try {
      await postBarPair(code);
      onPaired();
    } catch (err) {
      setError(barPairErrorKey(err));
      setSubmitting(false);
    }
  }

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
          {disconnected ? (
            <div
              role="status"
              className="mb-5 rounded-xl border px-4 py-3 text-sm font-medium"
              style={{
                backgroundColor: "var(--f-amber-bg)",
                borderColor: "var(--f-border)",
                color: "var(--f-amber)",
              }}
            >
              {t("bar.disconnected")}
            </div>
          ) : null}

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
                    {idx + 1}
                  </span>
                  <span className="pt-0.5 leading-snug">{step}</span>
                </li>
              ),
            )}
          </ol>

          <form onSubmit={handleSubmit} className="mt-6" noValidate>
            {error ? (
              <div className="mb-4">
                <ErrorAlert message={t(error)} />
              </div>
            ) : null}
            <label
              htmlFor="bar-code"
              className="mb-1.5 block text-sm font-medium"
            >
              {t("bar.codeLabel")}
            </label>
            <div className="flex flex-col gap-3 sm:flex-row">
              <input
                id="bar-code"
                type="text"
                autoComplete="off"
                autoCapitalize="characters"
                spellCheck={false}
                value={codeInput}
                onChange={(e) => setCodeInput(e.target.value)}
                placeholder={t("bar.codePlaceholder")}
                disabled={submitting}
                className="tabular-mono min-h-[52px] w-full min-w-0 flex-1 rounded-xl border px-3.5 text-xl outline-none focus:ring-2"
                style={{
                  backgroundColor: "var(--f-canvas)",
                  borderColor: "var(--f-border)",
                  color: "var(--f-text)",
                }}
              />
              <Button
                type="submit"
                variant="primary"
                disabled={submitting}
                className="min-h-[52px] px-6 text-base"
              >
                {submitting ? t("bar.connecting") : t("bar.connect")}
              </Button>
            </div>
          </form>

          <p className="mt-5 text-sm">
            <Link
              to="/login"
              className="inline-flex min-h-[44px] items-center font-medium underline underline-offset-4 hover:opacity-80"
              style={{ color: "var(--f-amber)" }}
            >
              {t("bar.ownerSignIn")}
            </Link>
          </p>
        </section>
      </main>
    </div>
  );
}
