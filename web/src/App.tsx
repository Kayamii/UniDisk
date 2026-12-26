import { useEffect } from "react";
import { Navigate, Route, Routes, useLocation, useNavigate } from "react-router";
import { seesLinks, seesPool, useAuth } from "./lib/auth";
import { FavoritesProvider } from "./lib/favorites";
import { UploadsProvider } from "./lib/uploads";
import { AppLayout } from "./components/AppLayout";
import { LoginPage } from "./pages/LoginPage";
import { ChangePasswordPage } from "./pages/ChangePasswordPage";
import { FilesPage } from "./pages/FilesPage";
import { PoolPage } from "./pages/PoolPage";
import { MyStoragePage } from "./pages/MyStoragePage";
import { LinksPage } from "./pages/LinksPage";
import { RequestsPage } from "./pages/RequestsPage";
import { ProvidersPage } from "./pages/ProvidersPage";
import { TransfersPage } from "./pages/TransfersPage";
import { TrashPage } from "./pages/TrashPage";
import { UsersPage } from "./pages/UsersPage";
import { RolesPage } from "./pages/RolesPage";
import { ApiKeysPage } from "./pages/ApiKeysPage";

export default function App() {
  const { user, loading, can } = useAuth();
  const { key, pathname } = useLocation();
  const navigate = useNavigate();

  // People who can't upload start where their files are: shared with them.
  const startShared = !!user && !user.must_change_password && can("files.view") && !can("files.upload") && !can("files.all");
  useEffect(() => {
    if (startShared && pathname === "/") navigate("/shared", { replace: true });
    // Only on arrival: afterwards they can open Files themselves.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [startShared]);

  if (loading) {
    return (
      <div className="flex h-screen items-center justify-center text-muted-foreground">
        Loading…
      </div>
    );
  }

  if (!user) {
    return <LoginPage />;
  }

  // Force the password change before anything else is reachable.
  if (user.must_change_password) {
    return <ChangePasswordPage forced />;
  }

  return (
    <UploadsProvider key={user.id}>
    <FavoritesProvider>
      <AppLayout>
        <Routes>
          {/* Keyed by navigation: choosing the page again goes back to its top.
              Typed addresses all have the same key, so the page is part of it. */}
          {can("files.view") && <Route path="/" element={<FilesPage key={`mine ${key}`} scope="mine" />} />}
          {can("files.view") && <Route path="/shared" element={<FilesPage key={`shared ${key}`} scope="shared" />} />}
          {can("files.view") && <Route path="/recent" element={<FilesPage key={`recent ${key}`} scope="recent" />} />}
          {can("files.view") && <Route path="/favorites" element={<FilesPage key={`favorites ${key}`} scope="favorites" />} />}
          {can("files.view") && <Route path="/transfers" element={<TransfersPage />} />}
          {can("files.delete") && <Route path="/trash" element={<TrashPage key={key} />} />}
          {can("files.view") && <Route path="/pool" element={seesPool(can) ? <PoolPage /> : <MyStoragePage />} />}
          {seesLinks(can) && <Route path="/links" element={<LinksPage />} />}
          {can("files.upload") && <Route path="/requests" element={<RequestsPage />} />}
          {can("files.view") && <Route path="/keys" element={<ApiKeysPage />} />}
          {can("providers.manage") && <Route path="/providers" element={<ProvidersPage />} />}
          {can("users.manage") && <Route path="/users" element={<UsersPage />} />}
          {can("roles.manage") && <Route path="/roles" element={<RolesPage />} />}
          <Route path="*" element={<Navigate to={can("files.view") ? "/" : seesLinks(can) ? "/links" : "/account"} replace />} />
          <Route path="/account" element={<ChangePasswordPage />} />
        </Routes>
      </AppLayout>
    </FavoritesProvider>
    </UploadsProvider>
  );
}
