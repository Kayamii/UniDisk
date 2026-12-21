import { useEffect, useLayoutEffect, useRef, useState, type ReactNode } from "react";
import { NavLink, useLocation } from "react-router";
import { Files, HardDrive, Plug, Users, Shield, KeyRound, KeySquare, Moon, Sun, LogOut } from "lucide-react";
import { cn } from "@/lib/utils";
import { useAuth } from "@/lib/auth";
import type { Privilege } from "@/lib/api";
import { Button } from "@/components/ui/button";
import { Logo } from "@/components/Logo";
import { DemoBanner } from "@/components/DemoBanner";

// Each nav item is shown only if the user holds its required privilege.
const nav: { to: string; label: string; icon: typeof Files; end: boolean; priv: Privilege }[] = [
  { to: "/", label: "Files", icon: Files, end: true, priv: "files.view" },
  { to: "/pool", label: "Storage Pool", icon: HardDrive, end: false, priv: "files.view" },
  { to: "/keys", label: "API Keys", icon: KeySquare, end: false, priv: "files.view" },
  { to: "/providers", label: "Providers", icon: Plug, end: false, priv: "providers.manage" },
  { to: "/users", label: "Users", icon: Users, end: false, priv: "users.manage" },
  { to: "/roles", label: "Roles", icon: Shield, end: false, priv: "roles.manage" },
];

function useTheme() {
  const [light, setLight] = useState(() => localStorage.getItem("unidisk_theme") === "light");
  useEffect(() => {
    document.documentElement.classList.toggle("light", light);
    localStorage.setItem("unidisk_theme", light ? "light" : "dark");
  }, [light]);
  return { light, toggle: () => setLight((v) => !v) };
}

/**
 * useNavPill measures the active nav link so a single highlight can slide
 * between items. It slides only from one item to another; when it appears
 * (first paint, or coming back from a page outside the list such as
 * /account) it fades in where it belongs, and it fades out when the current
 * page isn't in the list.
 */
function useNavPill(pathname: string, items: string) {
  const ref = useRef<HTMLElement>(null);
  const [pill, setPill] = useState({ top: 0, height: 0, visible: false, slide: false });
  useLayoutEffect(() => {
    const nav = ref.current;
    if (!nav) return;
    const measure = () => {
      const active = nav.querySelector<HTMLElement>('a[aria-current="page"]');
      setPill((p) =>
        active
          ? { top: active.offsetTop, height: active.offsetHeight, visible: true, slide: p.visible }
          : { ...p, visible: false, slide: false }
      );
    };
    measure();
    // Re-measure when the nav itself changes size (fonts, zoom, layout),
    // not only when the window does.
    const ro = new ResizeObserver(measure);
    ro.observe(nav);
    return () => ro.disconnect();
  }, [pathname, items]);
  return { ref, ...pill };
}

export function AppLayout({ children }: { children: ReactNode }) {
  const { user, logout, can } = useAuth();
  const { light, toggle } = useTheme();
  const visibleNav = nav.filter((item) => can(item.priv));
  const pill = useNavPill(useLocation().pathname, visibleNav.map((i) => i.to).join(" "));
  const navRef = pill.ref;

  return (
    <div className="flex h-screen overflow-hidden bg-background">
      <aside className="flex w-60 shrink-0 flex-col border-r">
        <div className="flex h-14 items-center gap-2 border-b px-5">
          <Logo brand className="h-7 w-7" />
          <span className="text-base font-semibold tracking-tight">UniDisk</span>
        </div>

        <nav ref={navRef} className="relative flex-1 space-y-1 p-3">
          {/* One highlight that slides to the active item. */}
          <span
            aria-hidden
            className={cn(
              "absolute inset-x-3 top-0 rounded-md bg-accent",
              pill.slide
                ? "transition-[transform,height,opacity] duration-300 ease-out motion-reduce:transition-opacity"
                : "transition-opacity duration-200",
            )}
            style={{ transform: `translateY(${pill.top}px)`, height: pill.height, opacity: pill.visible ? 1 : 0 }}
          />
          {visibleNav.map((item) => (
            <NavLink
              key={item.to}
              to={item.to}
              end={item.end}
              className={({ isActive }) =>
                cn(
                  "group relative flex items-center gap-3 rounded-md px-3 py-2 text-sm font-medium transition-colors duration-150",
                  isActive
                    ? "text-accent-foreground"
                    : "text-muted-foreground hover:bg-accent/40 hover:text-foreground"
                )
              }
            >
              {({ isActive }) => (
                <>
                  <item.icon
                    className={cn(
                      "h-4 w-4 transition-colors duration-150",
                      isActive && "text-brand",
                    )}
                  />
                  {item.label}
                </>
              )}
            </NavLink>
          ))}
        </nav>

        <div className="space-y-2 border-t p-3">
          <div className="flex items-center justify-between px-1">
            <div className="min-w-0">
              <p className="truncate text-xs font-medium" title={user?.email}>
                {user?.email}
              </p>
              {user?.role_name && (
                <p className="text-[11px] text-muted-foreground">{user.role_name}</p>
              )}
            </div>
            <Button variant="ghost" size="icon" className="h-7 w-7" onClick={toggle} title="Toggle theme">
              {light ? <Moon className="h-4 w-4" /> : <Sun className="h-4 w-4" />}
            </Button>
          </div>
          <NavLink
            to="/account"
            className={({ isActive }) =>
              cn(
                "flex items-center gap-3 rounded-md px-3 py-2 text-sm font-medium transition-colors",
                isActive
                  ? "bg-accent text-accent-foreground"
                  : "text-muted-foreground hover:bg-accent/50 hover:text-foreground"
              )
            }
          >
            <KeyRound className="h-4 w-4" />
            Change password
          </NavLink>
          <Button variant="outline" size="sm" className="w-full justify-start" onClick={logout}>
            <LogOut className="h-4 w-4" />
            Sign out
          </Button>
        </div>
      </aside>

      <main className="flex flex-1 flex-col overflow-y-auto">
        <DemoBanner />
        <div className="animate-page-in mx-auto w-full max-w-5xl px-8 py-8">{children}</div>
      </main>
    </div>
  );
}
