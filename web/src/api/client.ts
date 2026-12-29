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

export class ApiError extends Error {
  readonly status: number;

  constructor(status: number, message: string) {
    super(message);
    this.name = "ApiError";
    this.status = status;
  }
}

async function parseErrorMessage(resp: Response): Promise<string> {
  try {
    const data = (await resp.json()) as { error?: unknown };
    if (typeof data?.error === "string" && data.error.length > 0) {
      return data.error;
    }
  } catch {
    // Fall back to HTTP status text.
  }
  return resp.statusText || `HTTP ${resp.status}`;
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
    throw new ApiError(resp.status, await parseErrorMessage(resp));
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
