import { Navigate, Outlet, Route, Routes, useLocation } from "react-router-dom";
import { AuthProvider } from "./auth/AuthProvider";
import { BarPairPage } from "./bar/BarPairPage";
import { BarScreenPage } from "./bar/BarScreenPage";
import { I18nProvider } from "./i18n/I18nProvider";
import { AppPage } from "./pages/AppPage";
import { LoginPage } from "./pages/LoginPage";
import { PairPage } from "./pages/PairPage";
import { ThemeProvider, type Theme } from "./theme/ThemeProvider";

// Only owner routes load the owner session. Bar routes use their own session.
function OwnerRoutes() {
  return (
    <AuthProvider>
      <Outlet />
    </AuthProvider>
  );
}

function AppShell() {
  const location = useLocation();
  const defaultTheme: Theme = location.pathname.startsWith("/bar")
    ? "dark"
    : "light";

  return (
    <ThemeProvider defaultTheme={defaultTheme}>
      <Routes>
        <Route path="/" element={<Navigate to="/app" replace />} />
        <Route element={<OwnerRoutes />}>
          <Route path="/login" element={<LoginPage />} />
          <Route path="/app" element={<AppPage />} />
          <Route path="/pair" element={<PairPage />} />
        </Route>
        <Route path="/bar" element={<BarScreenPage />} />
        <Route path="/bar/pair" element={<BarPairPage />} />
        <Route path="*" element={<Navigate to="/app" replace />} />
      </Routes>
    </ThemeProvider>
  );
}

export function App() {
  return (
    <I18nProvider>
      <AppShell />
    </I18nProvider>
  );
}
