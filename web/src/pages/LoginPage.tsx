import { useState, type FormEvent } from "react";
import { Link, Navigate, useLocation } from "react-router-dom";
import { ApiError } from "../api/client";
import { useAuth } from "../auth/AuthProvider";
import { BeaconMark } from "../components/BeaconMark";
import { TopBar } from "../components/TopBar";
import { useI18n } from "../i18n/I18nProvider";

export function LoginPage() {
  const { status, login } = useAuth();
  const { t } = useI18n();
  const location = useLocation();
  const [email, setEmail] = useState("");
  const [password, setPassword] = useState("");
  const [error, setError] = useState<string | null>(null);
  const [submitting, setSubmitting] = useState(false);

  if (status === "authenticated") {
    return <Navigate to="/app" replace state={location.state} />;
  }

  async function handleSubmit(e: FormEvent) {
    e.preventDefault();
    setError(null);

    if (email.trim() === "" || password === "") {
      setError(t("login.errorRequired"));
      return;
    }

    setSubmitting(true);
    try {
      await login(email, password);
    } catch (err) {
      if (err instanceof ApiError) {
        if (err.status === 401) {
          setError(t("login.errorInvalid"));
        } else if (err.status === 429) {
          setError(t("login.errorRateLimited"));
        } else {
          setError(t("login.errorNetwork"));
        }
      } else {
        setError(t("login.errorNetwork"));
      }
      setPassword("");
    } finally {
      setSubmitting(false);
    }
  }

  return (
    <div className="flex min-h-screen flex-col">
      <TopBar />
      <main className="flex flex-1 items-center justify-center px-4 py-10">
        <div
          className="w-full max-w-md rounded-2xl border p-6 shadow-sm sm:p-8"
          style={{
            backgroundColor: "var(--f-surface)",
            borderColor: "var(--f-border)",
          }}
        >
          <div className="mb-6 flex flex-col items-center text-center">
            <BeaconMark size={40} />
            <h1 className="mt-4 text-2xl font-bold tracking-tight">
              {t("login.title")}
            </h1>
            <p className="mt-1.5 text-sm" style={{ color: "var(--f-muted)" }}>
              {t("login.subtitle")}
            </p>
          </div>

          {error ? (
            <div
              role="alert"
              className="mb-5 rounded-xl border px-4 py-3 text-sm font-medium"
              style={{
                backgroundColor: "var(--f-coral-bg)",
                borderColor: "var(--f-coral-border)",
                color: "var(--f-coral)",
              }}
            >
              {error}
            </div>
          ) : null}

          <form onSubmit={handleSubmit} className="space-y-4" noValidate>
            <div>
              <label
                htmlFor="login-email"
                className="mb-1.5 block text-sm font-medium"
              >
                {t("login.emailLabel")}
              </label>
              <input
                id="login-email"
                type="email"
                autoComplete="email"
                required
                value={email}
                onChange={(e) => setEmail(e.target.value)}
                placeholder={t("login.emailPlaceholder")}
                disabled={submitting}
                className="min-h-[44px] w-full rounded-xl border px-3.5 py-2.5 text-base outline-none focus:ring-2"
                style={{
                  backgroundColor: "var(--f-canvas)",
                  borderColor: "var(--f-border)",
                  color: "var(--f-text)",
                }}
              />
            </div>

            <div>
              <label
                htmlFor="login-password"
                className="mb-1.5 block text-sm font-medium"
              >
                {t("login.passwordLabel")}
              </label>
              <input
                id="login-password"
                type="password"
                autoComplete="current-password"
                required
                value={password}
                onChange={(e) => setPassword(e.target.value)}
                placeholder={t("login.passwordPlaceholder")}
                disabled={submitting}
                className="min-h-[44px] w-full rounded-xl border px-3.5 py-2.5 text-base outline-none focus:ring-2"
                style={{
                  backgroundColor: "var(--f-canvas)",
                  borderColor: "var(--f-border)",
                  color: "var(--f-text)",
                }}
              />
            </div>

            <button
              type="submit"
              disabled={submitting}
              className="mt-2 min-h-[48px] w-full cursor-pointer rounded-xl px-4 py-3 text-base font-semibold transition-opacity hover:opacity-90 disabled:cursor-not-allowed disabled:opacity-60"
              style={{
                backgroundColor: "var(--f-amber)",
                color: "var(--f-on-amber)",
              }}
            >
              {submitting ? t("login.submitting") : t("login.submit")}
            </button>
          </form>

          <div
            className="mt-6 border-t pt-4 text-center text-sm"
            style={{ borderColor: "var(--f-border)", color: "var(--f-muted)" }}
          >
            <Link
              to="/bar"
              className="font-medium underline underline-offset-4 hover:opacity-80"
              style={{ color: "var(--f-amber)" }}
            >
              {t("login.barLink")}
            </Link>
          </div>
        </div>
      </main>
    </div>
  );
}
