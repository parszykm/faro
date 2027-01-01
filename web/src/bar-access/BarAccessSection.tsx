import {
  useCallback,
  useEffect,
  useRef,
  useState,
  type FormEvent,
} from "react";
import {
  ApiError,
  deleteAllBarSessions,
  deleteBarSession,
  fetchBarSessions,
  postCreateBarCode,
  type BarPairingCodeDTO,
  type BarSessionDTO,
} from "../api/client";
import { Button } from "../components/Button";
import { ErrorAlert } from "../components/ErrorAlert";
import { useI18n } from "../i18n/I18nProvider";
import type { MessageKey } from "../i18n/messages";

interface BarAccessSectionProps {
  onUnauthorized: () => Promise<void>;
}

const cardStyle = {
  backgroundColor: "var(--f-surface)",
  borderColor: "var(--f-border)",
};

export function BarAccessSection({ onUnauthorized }: BarAccessSectionProps) {
  return (
    <div className="space-y-6">
      <PairingLinkCard onUnauthorized={onUnauthorized} />
      <SessionsCard onUnauthorized={onUnauthorized} />
    </div>
  );
}

function PairingLinkCard({ onUnauthorized }: BarAccessSectionProps) {
  const { locale, t } = useI18n();
  const [label, setLabel] = useState("");
  const [created, setCreated] = useState<BarPairingCodeDTO | null>(null);
  const [error, setError] = useState<MessageKey | null>(null);
  const [submitting, setSubmitting] = useState(false);

  async function handleSubmit(e: FormEvent) {
    e.preventDefault();
    setError(null);
    setSubmitting(true);
    try {
      setCreated(await postCreateBarCode(label));
      setLabel("");
    } catch (err) {
      if (err instanceof ApiError && err.status === 401) {
        await onUnauthorized();
        return;
      }
      setError(
        err instanceof ApiError && err.code === "invalid_label"
          ? "barAccess.errorInvalidLabel"
          : "barAccess.errorGeneric",
      );
    } finally {
      setSubmitting(false);
    }
  }

  return (
    <section
      className="rounded-2xl border p-6 shadow-sm sm:p-8"
      style={cardStyle}
    >
      <h2 className="text-xl font-bold tracking-tight">
        {t("barAccess.heading")}
      </h2>
      <p className="mt-1.5 text-sm" style={{ color: "var(--f-muted)" }}>
        {t("barAccess.subtitle")}
      </p>

      <form onSubmit={handleSubmit} className="mt-5" noValidate>
        {error ? (
          <div className="mb-4">
            <ErrorAlert message={t(error)} />
          </div>
        ) : null}
        <label
          htmlFor="bar-access-label"
          className="mb-1.5 block text-sm font-medium"
        >
          {t("barAccess.labelLabel")}
        </label>
        <div className="flex flex-col gap-3 sm:flex-row">
          <input
            id="bar-access-label"
            type="text"
            autoComplete="off"
            value={label}
            onChange={(e) => setLabel(e.target.value)}
            placeholder={t("barAccess.labelPlaceholder")}
            disabled={submitting}
            className="min-h-[44px] w-full min-w-0 flex-1 rounded-xl border px-3.5 py-2.5 text-base outline-none focus:ring-2"
            style={{
              backgroundColor: "var(--f-canvas)",
              borderColor: "var(--f-border)",
              color: "var(--f-text)",
            }}
          />
          <Button type="submit" variant="primary" disabled={submitting}>
            {submitting ? t("barAccess.generating") : t("barAccess.generate")}
          </Button>
        </div>
        <p className="mt-1.5 text-xs" style={{ color: "var(--f-muted)" }}>
          {t("barAccess.labelHint")}
        </p>
      </form>

      {created ? (
        // A new code resets the copy confirmation.
        <PairingLink key={created.code} created={created} locale={locale} />
      ) : null}
    </section>
  );
}

function PairingLink({
  created,
  locale,
}: {
  created: BarPairingCodeDTO;
  locale: string;
}) {
  const { t } = useI18n();
  const [copied, setCopied] = useState<"link" | "code" | "failed" | null>(null);
  const link = `${window.location.origin}/bar/pair#${created.code}`;
  const time = new Intl.DateTimeFormat(locale, { timeStyle: "short" }).format(
    new Date(created.expires_at),
  );

  async function copy(what: "link" | "code") {
    try {
      await navigator.clipboard.writeText(what === "link" ? link : created.code);
      setCopied(what);
    } catch {
      // Also when the page is not served over HTTPS.
      setCopied("failed");
    }
  }

  return (
    <div
      className="mt-6 rounded-xl border p-5"
      style={{
        backgroundColor: "var(--f-surface-elev)",
        borderColor: "var(--f-border)",
      }}
    >
      <h3 className="text-sm font-semibold">
        {t("barAccess.codeHeading")}
        {created.label ? ` · ${created.label}` : ""}
      </h3>
      <p className="tabular-mono mt-3 text-3xl font-bold tracking-widest">
        {created.code}
      </p>
      <p className="tabular-mono mt-2 text-sm break-all select-all">{link}</p>
      <p className="mt-2 text-sm" style={{ color: "var(--f-muted)" }}>
        {t("barAccess.codeNote", { time })}
      </p>
      <div className="mt-4 flex flex-wrap gap-3">
        <Button onClick={() => copy("link")}>
          {copied === "link" ? t("barAccess.copied") : t("barAccess.copyLink")}
        </Button>
        <Button onClick={() => copy("code")}>
          {copied === "code" ? t("barAccess.copied") : t("barAccess.copyCode")}
        </Button>
      </div>
      {copied === "failed" ? (
        <div className="mt-4">
          <ErrorAlert message={t("barAccess.copyFailed")} />
        </div>
      ) : null}
    </div>
  );
}

function SessionsCard({ onUnauthorized }: BarAccessSectionProps) {
  const { locale, t } = useI18n();
  // null until the first complete response.
  const [sessions, setSessions] = useState<BarSessionDTO[] | null>(null);
  const [loadFailed, setLoadFailed] = useState(false);
  const [busy, setBusy] = useState(false);
  const [confirmingAll, setConfirmingAll] = useState(false);
  const [actionFailed, setActionFailed] = useState(false);

  // Only the newest list request may change the list. An older response could
  // bring back a revoked session.
  const latestRequest = useRef(0);

  const load = useCallback(async () => {
    const request = ++latestRequest.current;
    try {
      const list = await fetchBarSessions();
      if (request === latestRequest.current) {
        setSessions(list);
        setLoadFailed(false);
      }
    } catch (err) {
      if (request !== latestRequest.current) {
        return;
      }
      if (err instanceof ApiError && err.status === 401) {
        await onUnauthorized();
        return;
      }
      setLoadFailed(true);
    }
  }, [onUnauthorized]);

  useEffect(() => {
    void load();
    // The owner usually comes back from pairing the tablet.
    function handleVisibility() {
      if (document.visibilityState === "visible") {
        void load();
      }
    }
    document.addEventListener("visibilitychange", handleVisibility);
    return () => {
      latestRequest.current++;
      document.removeEventListener("visibilitychange", handleVisibility);
    };
  }, [load]);

  async function run(
    action: () => Promise<void>,
    remaining: (list: BarSessionDTO[]) => BarSessionDTO[],
  ) {
    setBusy(true);
    setActionFailed(false);
    try {
      try {
        await action();
      } catch (err) {
        // Not found means it is already gone, which is what the owner wanted.
        if (!(err instanceof ApiError && err.status === 404)) {
          throw err;
        }
      }
      setSessions((prev) => (prev ? remaining(prev) : prev));
      setConfirmingAll(false);
      await load();
    } catch (err) {
      if (err instanceof ApiError && err.status === 401) {
        await onUnauthorized();
        return;
      }
      setActionFailed(true);
    } finally {
      setBusy(false);
    }
  }

  async function handleRefresh() {
    setActionFailed(false);
    setBusy(true);
    await load();
    setBusy(false);
  }

  const formatTime = (iso: string) =>
    new Intl.DateTimeFormat(locale, {
      dateStyle: "medium",
      timeStyle: "short",
    }).format(new Date(iso));

  return (
    <section
      className="rounded-2xl border p-6 shadow-sm sm:p-8"
      style={cardStyle}
    >
      <div className="flex flex-wrap items-center justify-between gap-3">
        <h2 className="text-xl font-bold tracking-tight">
          {t("barAccess.sessionsHeading")}
        </h2>
        <div className="flex flex-wrap items-center gap-3">
          <Button onClick={handleRefresh} disabled={busy}>
            {t("barAccess.refresh")}
          </Button>
          {sessions && sessions.length > 0 && !confirmingAll ? (
            <Button
              variant="danger"
              onClick={() => setConfirmingAll(true)}
              disabled={busy}
            >
              {t("barAccess.revokeAll")}
            </Button>
          ) : null}
        </div>
      </div>

      {confirmingAll ? (
        <div
          className="mt-4 flex flex-wrap items-center gap-3 rounded-xl border p-4"
          style={{ borderColor: "var(--f-coral-border)" }}
        >
          <span className="mr-auto text-sm font-medium">
            {t("barAccess.revokeAllQuestion")}
          </span>
          <Button onClick={() => setConfirmingAll(false)} disabled={busy}>
            {t("common.cancel")}
          </Button>
          <Button
            variant="danger"
            onClick={() => run(deleteAllBarSessions, () => [])}
            disabled={busy}
          >
            {t("barAccess.revokeAllConfirm")}
          </Button>
        </div>
      ) : null}

      {loadFailed || actionFailed ? (
        <div className="mt-4">
          <ErrorAlert
            message={t(
              actionFailed ? "barAccess.errorGeneric" : "barAccess.sessionsError",
            )}
          />
        </div>
      ) : null}

      {sessions === null ? (
        loadFailed ? null : (
          <p className="mt-5 text-sm" style={{ color: "var(--f-muted)" }}>
            {t("barAccess.sessionsLoading")}
          </p>
        )
      ) : sessions.length === 0 ? (
        <p className="mt-5 text-sm" style={{ color: "var(--f-muted)" }}>
          {t("barAccess.sessionsEmpty")}
        </p>
      ) : (
        <ul className="mt-5">
          {sessions.map((session) => {
            const name = session.label || t("barAccess.defaultLabel");
            return (
              <li
                key={session.id}
                className="flex flex-wrap items-center justify-between gap-3 border-t py-4 last:pb-0"
                style={{ borderColor: "var(--f-border)" }}
              >
                <div className="min-w-0">
                  <p className="text-base font-semibold break-words">{name}</p>
                  <p
                    className="mt-0.5 text-sm"
                    style={{ color: "var(--f-muted)" }}
                  >
                    {t("barAccess.pairedAt", {
                      time: formatTime(session.created_at),
                    })}
                    {" · "}
                    {t("barAccess.lastSeen", {
                      time: formatTime(session.last_seen_at),
                    })}
                  </p>
                </div>
                <Button
                  variant="danger"
                  aria-label={t("barAccess.revokeAria", { label: name })}
                  onClick={() =>
                    run(
                      () => deleteBarSession(session.id),
                      (list) => list.filter((s) => s.id !== session.id),
                    )
                  }
                  disabled={busy}
                >
                  {t("barAccess.revoke")}
                </Button>
              </li>
            );
          })}
        </ul>
      )}
    </section>
  );
}
