import {
  useEffect,
  useRef,
  useState,
  type FormEvent,
  type RefObject,
} from "react";
import { ApiError, postPairLamp, type LampDTO } from "../api/client";
import { useI18n } from "../i18n/I18nProvider";
import { parsePairingCodeInput } from "./pairingCode";

const MAX_NAME_CHARS = 40;
const MAX_DESCRIPTION_CHARS = 200;

// Invisible format characters, which the server removes too. Joiners stay,
// because emoji need them; the server decides which ones are meaningful.
const INVISIBLE_RE = /(?!\u200d)\p{Cf}/gu;

function normalizeText(value: string): string {
  return value
    .replace(INVISIBLE_RE, "")
    .normalize("NFC")
    .trim()
    .replace(/\s+/g, " ");
}

interface PairLampDialogProps {
  open: boolean;
  initialCode: string;
  invalidLink: boolean;
  onClose: () => void;
  onPaired: (lamp: LampDTO) => void;
  onRefreshLamps: () => void;
  onUnauthorized: () => Promise<void>;
}

function hasControlChar(value: string): boolean {
  for (let i = 0; i < value.length; i++) {
    const code = value.charCodeAt(i);
    if (code <= 0x1f || (code >= 0x7f && code <= 0x9f)) {
      return true;
    }
  }
  return false;
}

export function PairLampDialog({
  open,
  initialCode,
  invalidLink,
  onClose,
  onPaired,
  onRefreshLamps,
  onUnauthorized,
}: PairLampDialogProps) {
  const { t } = useI18n();
  const dialogRef = useRef<HTMLDialogElement>(null);
  const initialFocusRef = useRef<HTMLInputElement>(null);
  const [submitting, setSubmitting] = useState(false);

  useEffect(() => {
    const dialog = dialogRef.current;
    if (!dialog) {
      return;
    }
    if (open) {
      if (!dialog.open) {
        dialog.showModal();
      }
      // showModal() focuses the first control, which is the close button.
      initialFocusRef.current?.focus();
    } else if (dialog.open) {
      dialog.close();
    }
  }, [open]);

  return (
    <dialog
      ref={dialogRef}
      aria-labelledby="pair-lamp-title"
      onCancel={(e) => {
        e.preventDefault();
        // Browsers let a page refuse Escape only once in a row. A cancel event
        // that is not cancelable closes the dialog whatever we do.
        if (!submitting || !e.nativeEvent.cancelable) {
          onClose();
        }
      }}
      onClose={() => {
        // Keep the owner state in step with a dialog the browser closed itself.
        if (open) {
          onClose();
        }
      }}
      className="m-auto w-[calc(100%-2rem)] max-w-lg rounded-2xl border p-0 shadow-xl backdrop:bg-black/50"
      style={{
        backgroundColor: "var(--f-surface)",
        borderColor: "var(--f-border)",
        color: "var(--f-text)",
      }}
    >
      <div className="p-6 sm:p-7">
        <div className="flex items-start justify-between gap-4">
          <div>
            <h2
              id="pair-lamp-title"
              className="text-xl font-bold tracking-tight"
            >
              {t("pair.title")}
            </h2>
            <p className="mt-1 text-sm" style={{ color: "var(--f-muted)" }}>
              {t("pair.subtitle")}
            </p>
          </div>
          <button
            type="button"
            onClick={onClose}
            disabled={submitting}
            aria-label={t("common.cancel")}
            className="min-h-[44px] min-w-[44px] cursor-pointer rounded-lg border px-2.5 text-sm font-medium transition-opacity hover:opacity-80 disabled:opacity-50"
            style={{
              borderColor: "var(--f-border)",
              backgroundColor: "var(--f-canvas)",
              color: "var(--f-text)",
            }}
          >
            ✕
          </button>
        </div>

        {/* Mounted only while open, so it starts from fresh initial values. */}
        {open ? (
          <PairLampForm
            key={`${initialCode}|${invalidLink}`}
            initialCode={initialCode}
            invalidLink={invalidLink}
            initialFocusRef={initialFocusRef}
            submitting={submitting}
            onSubmittingChange={setSubmitting}
            onClose={onClose}
            onPaired={onPaired}
            onRefreshLamps={onRefreshLamps}
            onUnauthorized={onUnauthorized}
          />
        ) : null}
      </div>
    </dialog>
  );
}

interface PairLampFormProps extends Omit<PairLampDialogProps, "open"> {
  initialFocusRef: RefObject<HTMLInputElement | null>;
  submitting: boolean;
  onSubmittingChange: (submitting: boolean) => void;
}

function PairLampForm({
  initialCode,
  invalidLink,
  initialFocusRef,
  submitting,
  onSubmittingChange,
  onClose,
  onPaired,
  onRefreshLamps,
  onUnauthorized,
}: PairLampFormProps) {
  const { t } = useI18n();
  const [codeInput, setCodeInput] = useState(initialCode);
  const [name, setName] = useState("");
  const [description, setDescription] = useState("");
  const [error, setError] = useState<string | null>(
    invalidLink ? t("pair.errorInvalidLink") : null,
  );

  async function handleSubmit(e: FormEvent) {
    e.preventDefault();
    setError(null);

    const parsedCode = parsePairingCodeInput(codeInput);
    if (!parsedCode) {
      setError(t("pair.errorInvalidCode"));
      return;
    }

    const collapsedName = normalizeText(name);
    const nameLen = Array.from(collapsedName).length;
    if (
      nameLen < 1 ||
      nameLen > MAX_NAME_CHARS ||
      hasControlChar(name)
    ) {
      setError(t("pair.errorInvalidName"));
      return;
    }

    const collapsedDesc = normalizeText(description);
    const descLen = Array.from(collapsedDesc).length;
    if (descLen > MAX_DESCRIPTION_CHARS || hasControlChar(description)) {
      setError(t("pair.errorInvalidDescription"));
      return;
    }

    onSubmittingChange(true);
    try {
      const created = await postPairLamp(
        parsedCode,
        collapsedName,
        collapsedDesc,
      );
      onPaired(created);
    } catch (err) {
      if (err instanceof ApiError) {
        if (err.status === 401) {
          await onUnauthorized();
          return;
        }
        switch (err.code) {
          case "invalid_pairing_code":
            setError(t("pair.errorInvalidCode"));
            return;
          case "invalid_name":
            setError(t("pair.errorInvalidName"));
            return;
          case "invalid_description":
            setError(t("pair.errorInvalidDescription"));
            return;
          case "venue_not_found":
            setError(t("pair.errorVenueNotFound"));
            return;
          case "unknown_pairing_code":
            setError(t("pair.errorUnknownCode"));
            return;
          case "lamp_paired_elsewhere":
            setError(t("pair.errorPairedElsewhere"));
            return;
          case "lamp_already_paired":
            onRefreshLamps();
            setError(
              t("pair.errorAlreadyPaired", {
                name: err.lampName ?? "",
              }),
            );
            return;
          case "lamp_name_taken":
            setError(t("pair.errorNameTaken"));
            return;
          case "too_many_attempts":
            setError(t("pair.errorTooManyAttempts"));
            return;
        }
      }
      setError(t("pair.errorGeneric"));
    } finally {
      onSubmittingChange(false);
    }
  }

  return (
    <>
      {error ? (
        <div
          role="alert"
          className="mt-5 rounded-xl border px-4 py-3 text-sm font-medium"
          style={{
            backgroundColor: "var(--f-coral-bg)",
            borderColor: "var(--f-coral-border)",
            color: "var(--f-coral)",
          }}
        >
          {error}
        </div>
      ) : null}

      <form onSubmit={handleSubmit} className="mt-5 space-y-4" noValidate>
        <div>
          <label
            htmlFor="pair-lamp-code"
            className="mb-1.5 block text-sm font-medium"
          >
            {t("pair.codeLabel")}
          </label>
          <input
            id="pair-lamp-code"
            ref={initialCode ? undefined : initialFocusRef}
            type="text"
            autoComplete="off"
            spellCheck={false}
            required
            value={codeInput}
            onChange={(e) => setCodeInput(e.target.value)}
            placeholder={t("pair.codePlaceholder")}
            disabled={submitting}
            className="tabular-mono min-h-[44px] w-full rounded-xl border px-3.5 py-2.5 text-base outline-none focus:ring-2"
            style={{
              backgroundColor: "var(--f-canvas)",
              borderColor: "var(--f-border)",
              color: "var(--f-text)",
            }}
          />
          <p className="mt-1.5 text-xs" style={{ color: "var(--f-muted)" }}>
            {t("pair.codeHint")}
          </p>
        </div>

        <div>
          <label
            htmlFor="pair-lamp-name"
            className="mb-1.5 block text-sm font-medium"
          >
            {t("pair.nameLabel")}
          </label>
          <input
            id="pair-lamp-name"
            ref={initialCode ? initialFocusRef : undefined}
            type="text"
            autoComplete="off"
            required
            value={name}
            onChange={(e) => setName(e.target.value)}
            placeholder={t("pair.namePlaceholder")}
            disabled={submitting}
            className="min-h-[44px] w-full rounded-xl border px-3.5 py-2.5 text-base outline-none focus:ring-2"
            style={{
              backgroundColor: "var(--f-canvas)",
              borderColor: "var(--f-border)",
              color: "var(--f-text)",
            }}
          />
          <p className="mt-1.5 text-xs" style={{ color: "var(--f-muted)" }}>
            {t("pair.nameHint")}
          </p>
        </div>

        <div>
          <label
            htmlFor="pair-lamp-description"
            className="mb-1.5 block text-sm font-medium"
          >
            {t("pair.descriptionLabel")}
          </label>
          <input
            id="pair-lamp-description"
            type="text"
            autoComplete="off"
            value={description}
            onChange={(e) => setDescription(e.target.value)}
            placeholder={t("pair.descriptionPlaceholder")}
            disabled={submitting}
            className="min-h-[44px] w-full rounded-xl border px-3.5 py-2.5 text-base outline-none focus:ring-2"
            style={{
              backgroundColor: "var(--f-canvas)",
              borderColor: "var(--f-border)",
              color: "var(--f-text)",
            }}
          />
          <p className="mt-1.5 text-xs" style={{ color: "var(--f-muted)" }}>
            {t("pair.descriptionHint")}
          </p>
        </div>

        <div className="flex flex-col-reverse gap-3 pt-2 sm:flex-row sm:justify-end">
          <button
            type="button"
            onClick={onClose}
            disabled={submitting}
            className="min-h-[44px] cursor-pointer rounded-xl border px-4 py-2.5 text-sm font-medium transition-opacity hover:opacity-85 disabled:opacity-50"
            style={{
              borderColor: "var(--f-border)",
              backgroundColor: "var(--f-canvas)",
              color: "var(--f-text)",
            }}
          >
            {t("common.cancel")}
          </button>
          <button
            type="submit"
            disabled={submitting}
            className="min-h-[48px] cursor-pointer rounded-xl px-5 py-2.5 text-base font-semibold transition-opacity hover:opacity-90 disabled:cursor-not-allowed disabled:opacity-60"
            style={{
              backgroundColor: "var(--f-amber)",
              color: "var(--f-on-amber)",
            }}
          >
            {submitting ? t("pair.submitting") : t("pair.submit")}
          </button>
        </div>
      </form>
    </>
  );
}
