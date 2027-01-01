import { useEffect, useState } from "react";
import { Link, useLocation, useNavigate } from "react-router-dom";
import { postBarPair } from "../api/client";
import { Button } from "../components/Button";
import { ErrorAlert } from "../components/ErrorAlert";
import { TopBar } from "../components/TopBar";
import { useI18n } from "../i18n/I18nProvider";
import type { MessageKey } from "../i18n/messages";
import { parsePairingFragment } from "../lamps/pairingCode";
import { barPairErrorKey } from "./pairErrors";

/**
 * /bar/pair#CODE. Opening the link never uses up the code, so link previews
 * and accidental taps are safe: only the button sends it.
 */
export function BarPairPage() {
  const { t } = useI18n();
  const location = useLocation();
  const navigate = useNavigate();
  const [code, setCode] = useState(() => parsePairingFragment(location.hash));
  const [error, setError] = useState<MessageKey | null>(null);
  const [submitting, setSubmitting] = useState(false);

  // Take the code out of the address bar and the browser history.
  useEffect(() => {
    if (location.hash) {
      setCode(parsePairingFragment(location.hash));
      setError(null);
      navigate(location.pathname, { replace: true });
    }
  }, [location.hash, location.pathname, navigate]);

  async function handleConfirm() {
    if (!code) {
      return;
    }
    setSubmitting(true);
    setError(null);
    try {
      await postBarPair(code);
      navigate("/bar", { replace: true });
    } catch (err) {
      setError(barPairErrorKey(err));
      setSubmitting(false);
    }
  }

  const shownError = code ? error : "barPair.errorInvalidLink";

  return (
    <div className="flex min-h-screen flex-col">
      <TopBar badge={t("bar.badge")} />
      <main className="flex flex-1 items-center justify-center px-4 py-10">
        <section
          className="w-full max-w-lg rounded-2xl border p-6 text-center shadow-sm sm:p-8"
          style={{
            backgroundColor: "var(--f-surface)",
            borderColor: "var(--f-border)",
          }}
        >
          <h1 className="text-2xl font-bold tracking-tight sm:text-3xl">
            {t("barPair.title")}
          </h1>
          <p
            className="mt-2 text-sm leading-relaxed sm:text-base"
            style={{ color: "var(--f-muted)" }}
          >
            {t("barPair.subtitle")}
          </p>

          {code ? (
            <p className="tabular-mono mt-6 text-4xl font-bold tracking-widest">
              {code}
            </p>
          ) : null}

          {shownError ? (
            <div className="mt-6 text-left">
              <ErrorAlert message={t(shownError)} />
            </div>
          ) : null}

          {code ? (
            <Button
              variant="primary"
              onClick={handleConfirm}
              disabled={submitting}
              className="mt-6 min-h-[56px] w-full text-base"
            >
              {submitting ? t("bar.connecting") : t("barPair.confirm")}
            </Button>
          ) : null}

          <p className="mt-4 text-sm">
            <Link
              to="/bar"
              className="inline-flex min-h-[44px] items-center font-medium underline underline-offset-4 hover:opacity-80"
              style={{ color: "var(--f-amber)" }}
            >
              {t("barPair.enterCode")}
            </Link>
          </p>
        </section>
      </main>
    </div>
  );
}
