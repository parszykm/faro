const CANONICAL_CODE_RE = /^[0-9A-HJKMNP-TV-Z]{8}$/;

export interface PairIntent {
  code: string | null;
  invalidLink?: boolean;
}

export interface PairingRouteState {
  pairIntent?: PairIntent;
}

/**
 * Normalizes a raw Crockford base32 pairing code (ignoring hyphens and
 * whitespace, mapping O->0 and I/L->1) and formats it as XXXX-XXXX.
 * Returns null if the input is not a valid 8-character code.
 */
export function normalizePairingCode(raw: string): string | null {
  const stripped = raw.replace(/[-\s]+/g, "").toUpperCase();
  const mapped = stripped.replace(/O/g, "0").replace(/[IL]/g, "1");
  if (!CANONICAL_CODE_RE.test(mapped)) {
    return null;
  }
  return `${mapped.slice(0, 4)}-${mapped.slice(4)}`;
}

/**
 * Parses a URL hash fragment (e.g. "#7K3M-Q9TX") into a formatted pairing code,
 * or null if missing or malformed.
 */
export function parsePairingFragment(hash: string): string | null {
  const trimmed = hash.trim();
  if (!trimmed) {
    return null;
  }
  const raw = trimmed.startsWith("#") ? trimmed.slice(1) : trimmed;
  if (!raw) {
    return null;
  }
  let decoded = raw;
  try {
    decoded = decodeURIComponent(raw);
  } catch {
    return null;
  }
  return normalizePairingCode(decoded);
}

/**
 * Accepts either a raw pairing code or a pasted pairing link on any host
 * (e.g. "https://faro.app/pair#7K3M-Q9TX", "/pair#7k3mq9tx", or "7k3m q9tx")
 * and returns the formatted XXXX-XXXX code, or null when invalid.
 */
export function parsePairingCodeInput(input: string): string | null {
  const trimmed = input.trim();
  if (!trimmed) {
    return null;
  }

  if (trimmed.startsWith("#")) {
    return parsePairingFragment(trimmed);
  }

  if (trimmed.includes("://")) {
    try {
      const parsed = new URL(trimmed);
      if (parsed.protocol !== "http:" && parsed.protocol !== "https:") {
        return null;
      }
      return parsePairingFragment(parsed.hash);
    } catch {
      return null;
    }
  }

  if (trimmed.startsWith("/")) {
    const hashIdx = trimmed.indexOf("#");
    if (hashIdx === -1) {
      return null;
    }
    return parsePairingFragment(trimmed.slice(hashIdx));
  }

  return normalizePairingCode(trimmed);
}

export function extractPairIntent(state: unknown): PairIntent | null {
  if (!state || typeof state !== "object") {
    return null;
  }
  const candidate = (state as PairingRouteState).pairIntent;
  if (!candidate || typeof candidate !== "object") {
    return null;
  }
  const code = typeof candidate.code === "string" ? candidate.code : null;
  const invalidLink = candidate.invalidLink === true;
  return { code, invalidLink };
}
