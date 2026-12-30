import { Navigate, useLocation } from "react-router-dom";
import {
  parsePairingFragment,
  type PairingRouteState,
} from "../lamps/pairingCode";

// /pair reads the code from the URL fragment (which browsers never send to the
// server) and immediately replaces the history entry with /app so the code
// leaves the address bar while surviving sign-in and venue onboarding.
export function PairPage() {
  const location = useLocation();
  const code = parsePairingFragment(location.hash);
  const nextState: PairingRouteState = code
    ? { pairIntent: { code } }
    : { pairIntent: { code: null, invalidLink: true } };

  return <Navigate to="/app" replace state={nextState} />;
}
