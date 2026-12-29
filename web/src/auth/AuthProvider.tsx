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

export type AuthStatus = "loading" | "authenticated" | "unauthenticated";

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
      setOwner(null);
      setVenueState(null);
      setStatus("unauthenticated");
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
    try {
      await postLogout();
    } finally {
      setOwner(null);
      setVenueState(null);
      setStatus("unauthenticated");
    }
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
