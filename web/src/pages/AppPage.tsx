import { useRef, useState, type FormEvent } from "react";
import { Navigate, useLocation, useNavigate } from "react-router-dom";
import { ApiError, postCreateVenue } from "../api/client";
import { useAuth } from "../auth/AuthProvider";
import { TopBar } from "../components/TopBar";
import { useI18n } from "../i18n/I18nProvider";
import { LampsSection } from "../lamps/LampsSection";
import { extractPairIntent } from "../lamps/pairingCode";

const MAX_VENUE_NAME_CHARS = 120;

function ErrorAlert({ message }: { message: string }) {
  return (
    <div
      role="alert"
      className="rounded-xl border px-4 py-3 text-sm font-medium"
      style={{
        backgroundColor: "var(--f-coral-bg)",
        borderColor: "var(--f-coral-border)",
        color: "var(--f-coral)",
      }}
    >
      {message}
    </div>
  );
}

export function AppPage() {
  const { status, owner, venue, logout, refresh, setVenue } = useAuth();
  const { t } = useI18n();
  const location = useLocation();
  const navigate = useNavigate();

  const [venueName, setVenueName] = useState("");
  const [error, setError] = useState<string | null>(null);
  const [creating, setCreating] = useState(false);
  const [signingOut, setSigningOut] = useState(false);
  const [signOutFailed, setSignOutFailed] = useState(false);
  const [retrying, setRetrying] = useState(false);
  // Track intentional sign-out synchronously so AuthProvider.logout() flipping
  // status="unauthenticated" never forwards a pending pairing code to /login.
  const signingOutRef = useRef(false);

  const pairIntent = extractPairIntent(location.state);

  if (status === "loading") {
    return (
      <div className="flex min-h-screen items-center justify-center">
        <p className="text-sm font-medium" style={{ color: "var(--f-muted)" }}>
          {t("common.loading")}
        </p>
      </div>
    );
  }

  async function handleRetry() {
    setRetrying(true);
    try {
      await refresh();
    } finally {
      setRetrying(false);
    }
  }

  if (status === "error") {
    return (
      <div className="flex min-h-screen flex-col">
        <TopBar />
        <main className="flex flex-1 items-center justify-center px-4 py-10">
          <div className="w-full max-w-md space-y-4">
            <ErrorAlert message={t("common.serverError")} />
            <button
              type="button"
              onClick={handleRetry}
              disabled={retrying}
              className="min-h-[48px] w-full cursor-pointer rounded-xl px-4 py-3 text-base font-semibold transition-opacity hover:opacity-90 disabled:cursor-not-allowed disabled:opacity-60"
              style={{
                backgroundColor: "var(--f-amber)",
                color: "var(--f-on-amber)",
              }}
            >
              {retrying ? t("common.loading") : t("common.retry")}
            </button>
          </div>
        </main>
      </div>
    );
  }

  if (status === "unauthenticated" || !owner) {
    return (
      <Navigate
        to="/login"
        replace
        state={signingOutRef.current ? null : location.state}
      />
    );
  }

  async function handleSignOut() {
    signingOutRef.current = true;
    setSigningOut(true);
    setSignOutFailed(false);
    try {
      await logout();
      navigate("/login", { replace: true, state: null });
    } catch {
      signingOutRef.current = false;
      setSignOutFailed(true);
    } finally {
      setSigningOut(false);
    }
  }

  function handleClearPairIntent() {
    navigate("/app", { replace: true, state: null });
  }

  async function handleCreateVenue(e: FormEvent) {
    e.preventDefault();
    setError(null);

    const trimmed = venueName.trim();
    const charLen = Array.from(trimmed).length;
    if (charLen < 1 || charLen > MAX_VENUE_NAME_CHARS) {
      setError(t("onboarding.errorInvalid"));
      return;
    }

    setCreating(true);
    try {
      const created = await postCreateVenue(trimmed);
      setVenue(created);
    } catch (err) {
      if (err instanceof ApiError) {
        if (err.status === 409) {
          await refresh();
          return;
        }
        if (err.status === 401) {
          await refresh();
          return;
        }
        if (err.status === 400) {
          setError(t("onboarding.errorInvalid"));
          return;
        }
      }
      setError(t("onboarding.errorGeneric"));
    } finally {
      setCreating(false);
    }
  }

  const signOutButton = (
    <button
      type="button"
      onClick={handleSignOut}
      disabled={signingOut}
      className="min-h-[44px] cursor-pointer rounded-lg border px-3.5 text-sm font-medium transition-opacity hover:opacity-85 disabled:opacity-60"
      style={{
        borderColor: "var(--f-border)",
        backgroundColor: "var(--f-surface)",
        color: "var(--f-text)",
      }}
    >
      {signingOut ? t("common.signingOut") : t("common.signOut")}
    </button>
  );

  const signOutAlert = signOutFailed ? (
    <div className="mx-auto w-full max-w-5xl px-4 pt-4 sm:px-6">
      <ErrorAlert message={t("common.signOutError")} />
    </div>
  ) : null;

  if (!venue) {
    return (
      <div className="flex min-h-screen flex-col">
        <TopBar badge={t("onboarding.badge")} rightSlot={signOutButton} />
        {signOutAlert}
        <main className="flex flex-1 items-center justify-center px-4 py-10">
          <div
            className="w-full max-w-lg rounded-2xl border p-6 shadow-sm sm:p-8"
            style={{
              backgroundColor: "var(--f-surface)",
              borderColor: "var(--f-border)",
            }}
          >
            <h1 className="text-2xl font-bold tracking-tight">
              {t("onboarding.title")}
            </h1>
            <p
              className="mt-2 text-sm leading-relaxed"
              style={{ color: "var(--f-muted)" }}
            >
              {t("onboarding.subtitle")}
            </p>

            {error ? (
              <div className="mt-5">
                <ErrorAlert message={error} />
              </div>
            ) : null}

            <form
              onSubmit={handleCreateVenue}
              className="mt-6 space-y-4"
              noValidate
            >
              <div>
                <label
                  htmlFor="venue-name"
                  className="mb-1.5 block text-sm font-medium"
                >
                  {t("onboarding.nameLabel")}
                </label>
                <input
                  id="venue-name"
                  type="text"
                  required
                  value={venueName}
                  onChange={(e) => setVenueName(e.target.value)}
                  placeholder={t("onboarding.namePlaceholder")}
                  disabled={creating}
                  className="min-h-[44px] w-full rounded-xl border px-3.5 py-2.5 text-base outline-none focus:ring-2"
                  style={{
                    backgroundColor: "var(--f-canvas)",
                    borderColor: "var(--f-border)",
                    color: "var(--f-text)",
                  }}
                />
                <p
                  className="mt-1.5 text-xs"
                  style={{ color: "var(--f-muted)" }}
                >
                  {t("onboarding.nameHint")}
                </p>
              </div>

              <button
                type="submit"
                disabled={creating}
                className="min-h-[48px] w-full cursor-pointer rounded-xl px-4 py-3 text-base font-semibold transition-opacity hover:opacity-90 disabled:cursor-not-allowed disabled:opacity-60"
                style={{
                  backgroundColor: "var(--f-amber)",
                  color: "var(--f-on-amber)",
                }}
              >
                {creating ? t("onboarding.submitting") : t("onboarding.submit")}
              </button>
            </form>
          </div>
        </main>
      </div>
    );
  }

  return (
    <div className="flex min-h-screen flex-col">
      <TopBar
        venueName={venue.name}
        badge={t("console.badge")}
        rightSlot={signOutButton}
      />
      {signOutAlert}
      <main className="mx-auto flex w-full max-w-5xl flex-1 flex-col gap-6 px-4 py-8 sm:px-6">
        <section
          className="rounded-2xl border p-6 shadow-sm sm:p-8"
          style={{
            backgroundColor: "var(--f-surface)",
            borderColor: "var(--f-border)",
          }}
        >
          <div className="flex flex-wrap items-center gap-2.5">
            <span
              className="inline-block h-2.5 w-2.5 rounded-full"
              style={{ backgroundColor: "var(--f-sage)" }}
              aria-hidden="true"
            />
            <span
              className="text-sm font-medium"
              style={{ color: "var(--f-sage)" }}
            >
              {t("console.statusIsolated")}
            </span>
          </div>

          <h1 className="mt-3 text-2xl font-bold tracking-tight sm:text-3xl">
            {venue.name}
          </h1>

          <div
            className="mt-5 flex flex-wrap items-center gap-2 border-t pt-4 text-xs sm:text-sm"
            style={{ borderColor: "var(--f-border)", color: "var(--f-muted)" }}
          >
            <span>{t("console.signedInAs")}</span>
            <span
              className="font-medium"
              style={{ color: "var(--f-text)" }}
            >
              {owner.email}
            </span>
          </div>
        </section>

        <LampsSection
          venueId={venue.id}
          pairIntent={pairIntent}
          onClearPairIntent={handleClearPairIntent}
          onUnauthorized={refresh}
        />
      </main>
    </div>
  );
}
