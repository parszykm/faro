export interface OwnerDTO {
  id: string;
  email: string;
}

export interface VenueDTO {
  id: string;
  name: string;
  created_at: string;
}

export interface SessionDTO {
  owner: OwnerDTO;
  venue: VenueDTO | null;
}

export interface LampDTO {
  id: string;
  name: string;
  description: string;
  pairing_code: string;
  paired_at: string;
  /** When the lamp's waiting call was made, or null while it is idle. */
  active_call_at: string | null;
}

export interface BarPairingCodeDTO {
  code: string;
  label: string;
  expires_at: string;
}

export interface BarSessionDTO {
  id: string;
  label: string;
  created_at: string;
  last_seen_at: string;
  expires_at: string;
}

export interface QueueCallDTO {
  id: string;
  lamp_id: string;
  table_name: string;
  description: string;
  called_at: string;
}

/** Payload of the "queue" stream event: always the full queue, oldest first. */
export interface QueueSnapshotDTO {
  server_time: string;
  escalation_threshold_seconds: number;
  calls: QueueCallDTO[];
}

export interface BarQueueDTO extends QueueSnapshotDTO {
  venue: { id: string; name: string };
}

export interface BarPairResponseDTO {
  venue: { id: string; name: string };
  session: { id: string; label: string; expires_at: string };
}

interface ListLampsDTO {
  lamps: LampDTO[];
}

export class ApiError extends Error {
  readonly status: number;
  readonly code?: string;
  readonly lampName?: string;

  constructor(
    status: number,
    message: string,
    code?: string,
    lampName?: string,
  ) {
    super(message);
    this.name = "ApiError";
    this.status = status;
    this.code = code;
    this.lampName = lampName;
  }
}

async function parseErrorDetail(
  resp: Response,
): Promise<{ message: string; code?: string; lampName?: string }> {
  const fallback = resp.statusText || `HTTP ${resp.status}`;
  try {
    const data = (await resp.json()) as {
      error?: unknown;
      code?: unknown;
      lamp_name?: unknown;
    };
    const message =
      typeof data?.error === "string" && data.error.length > 0
        ? data.error
        : fallback;
    const code =
      typeof data?.code === "string" && data.code.length > 0
        ? data.code
        : undefined;
    const lampName =
      typeof data?.lamp_name === "string" && data.lamp_name.length > 0
        ? data.lamp_name
        : undefined;
    return { message, code, lampName };
  } catch {
    return { message: fallback };
  }
}

async function requestJSON<T>(
  path: string,
  init: RequestInit = {},
): Promise<T> {
  const headers = new Headers(init.headers);
  if (init.body !== undefined && !headers.has("Content-Type")) {
    headers.set("Content-Type", "application/json");
  }

  const resp = await fetch(path, {
    credentials: "same-origin",
    ...init,
    headers,
  });

  if (!resp.ok) {
    const detail = await parseErrorDetail(resp);
    throw new ApiError(resp.status, detail.message, detail.code, detail.lampName);
  }
  if (resp.status === 204) {
    return undefined as T;
  }
  return (await resp.json()) as T;
}

export function fetchMe(): Promise<SessionDTO> {
  return requestJSON<SessionDTO>("/api/v1/auth/me", { method: "GET" });
}

export function postLogin(email: string, password: string): Promise<SessionDTO> {
  return requestJSON<SessionDTO>("/api/v1/auth/login", {
    method: "POST",
    body: JSON.stringify({ email, password }),
  });
}

export function postLogout(): Promise<void> {
  return requestJSON<void>("/api/v1/auth/logout", {
    method: "POST",
  });
}

export function postCreateVenue(name: string): Promise<VenueDTO> {
  return requestJSON<VenueDTO>("/api/v1/venue", {
    method: "POST",
    body: JSON.stringify({ name }),
  });
}

export async function fetchLamps(): Promise<LampDTO[]> {
  const data = await requestJSON<ListLampsDTO>("/api/v1/lamps", {
    method: "GET",
  });
  return data.lamps;
}

export function postPairLamp(
  pairingCode: string,
  name: string,
  description: string,
): Promise<LampDTO> {
  return requestJSON<LampDTO>("/api/v1/lamps/pair", {
    method: "POST",
    body: JSON.stringify({
      pairing_code: pairingCode,
      name,
      description,
    }),
  });
}

export function postCreateBarCode(label: string): Promise<BarPairingCodeDTO> {
  return requestJSON<BarPairingCodeDTO>("/api/v1/bar-access/codes", {
    method: "POST",
    body: JSON.stringify({ label }),
  });
}

export async function fetchBarSessions(): Promise<BarSessionDTO[]> {
  const data = await requestJSON<{ sessions: BarSessionDTO[] }>(
    "/api/v1/bar-access/sessions",
    { method: "GET" },
  );
  return data.sessions;
}

export function deleteBarSession(id: string): Promise<void> {
  return requestJSON<void>(
    `/api/v1/bar-access/sessions/${encodeURIComponent(id)}`,
    { method: "DELETE" },
  );
}

export function deleteAllBarSessions(): Promise<void> {
  return requestJSON<void>("/api/v1/bar-access/sessions", {
    method: "DELETE",
  });
}

export function postBarPair(pairingCode: string): Promise<BarPairResponseDTO> {
  return requestJSON<BarPairResponseDTO>("/api/v1/bar/pair", {
    method: "POST",
    body: JSON.stringify({ pairing_code: pairingCode }),
  });
}

export function fetchBarQueue(signal?: AbortSignal): Promise<BarQueueDTO> {
  return requestJSON<BarQueueDTO>("/api/v1/bar/queue", {
    method: "GET",
    signal,
  });
}
