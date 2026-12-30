import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useState,
  type ReactNode,
} from "react";
import {
  ApiError,
  fetchMe,
  postLogin,
  postLogout,
  type OwnerDTO,
  type VenueDTO,
} from "../api/client";

// "error" means the session state is unknown: the server failed or was
// unreachable. Only a 401 proves that the owner is signed out.
export type AuthStatus =
  | "loading"
  | "authenticated"
  | "unauthenticated"
  | "error";

interface AuthContextValue {
  status: AuthStatus;
  owner: OwnerDTO | null;
  venue: VenueDTO | null;
  login: (email: string, password: string) => Promise<void>;
  logout: () => Promise<void>;
  refresh: () => Promise<void>;
  setVenue: (venue: VenueDTO) => void;
}

const AuthContext = createContext<AuthContextValue | null>(null);

export function AuthProvider({ children }: { children: ReactNode }) {
  const [status, setStatus] = useState<AuthStatus>("loading");
  const [owner, setOwner] = useState<OwnerDTO | null>(null);
  const [venue, setVenueState] = useState<VenueDTO | null>(null);

  const refresh = useCallback(async () => {
    try {
      const session = await fetchMe();
      setOwner(session.owner);
      setVenueState(session.venue);
      setStatus("authenticated");
    } catch (err) {
      if (err instanceof ApiError && err.status === 401) {
        setOwner(null);
        setVenueState(null);
        setStatus("unauthenticated");
        return;
      }
      setStatus("error");
    }
  }, []);

  useEffect(() => {
    void refresh();
  }, [refresh]);

  const login = useCallback(async (email: string, password: string) => {
    const session = await postLogin(email, password);
    setOwner(session.owner);
    setVenueState(session.venue);
    setStatus("authenticated");
  }, []);

  const logout = useCallback(async () => {
    // On failure the session cookie is still valid, so stay signed in and let
    // the caller report the error.
    await postLogout();
    setOwner(null);
    setVenueState(null);
    setStatus("unauthenticated");
  }, []);

  const setVenue = useCallback((nextVenue: VenueDTO) => {
    setVenueState(nextVenue);
  }, []);

  const value = useMemo<AuthContextValue>(
    () => ({ status, owner, venue, login, logout, refresh, setVenue }),
    [status, owner, venue, login, logout, refresh, setVenue],
  );

  return <AuthContext.Provider value={value}>{children}</AuthContext.Provider>;
}

export function useAuth(): AuthContextValue {
  const ctx = useContext(AuthContext);
  if (!ctx) {
    throw new Error("useAuth must be used within AuthProvider");
  }
  return ctx;
}
