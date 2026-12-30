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
