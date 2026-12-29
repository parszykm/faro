import { Navigate, Route, Routes, useLocation } from "react-router-dom";
import { AuthProvider } from "./auth/AuthProvider";
import { I18nProvider } from "./i18n/I18nProvider";
import { AppPage } from "./pages/AppPage";
import { BarPairingPage } from "./pages/BarPairingPage";
import { LoginPage } from "./pages/LoginPage";
import { ThemeProvider, type Theme } from "./theme/ThemeProvider";

function AppShell() {
  const location = useLocation();
  const defaultTheme: Theme = location.pathname.startsWith("/bar")
    ? "dark"
    : "light";

  return (
    <ThemeProvider defaultTheme={defaultTheme}>
      <AuthProvider>
        <Routes>
          <Route path="/" element={<Navigate to="/app" replace />} />
          <Route path="/login" element={<LoginPage />} />
          <Route path="/app" element={<AppPage />} />
          <Route path="/bar" element={<BarPairingPage />} />
          <Route path="*" element={<Navigate to="/app" replace />} />
        </Routes>
      </AuthProvider>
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
