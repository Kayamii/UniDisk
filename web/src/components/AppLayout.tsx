import { useEffect, useLayoutEffect, useRef, useState, type ReactNode } from "react";
import { NavLink, useLocation, useNavigate } from "react-router";
import { Files, HardDrive, Plug, Users, Shield, KeyRound, KeySquare, Moon, Sun, LogOut, Menu, Share2, Clock, Star, Trash2, ArrowUpDown, Link2, Inbox } from "lucide-react";
import { cn, releaseNotes } from "@/lib/utils";
import { seesLinks, seesPool, useAuth } from "@/lib/auth";
import { api, type Privilege } from "@/lib/api";
import { useWaitingFiles } from "@/lib/requests";
import { Button } from "@/components/ui/button";
import { Logo } from "@/components/Logo";
import { DemoBanner } from "@/components/DemoBanner";
import { UploadCard } from "@/components/UploadCard";
import { Sheet, SheetContent, SheetTitle, SheetTrigger } from "@/components/ui/sheet";

// Each nav item is shown only if the user holds its required privilege.
const nav: { to: string; label: string; icon: typeof Files; end: boolean; priv: Privilege | "links" }[] = [
  { to: "/", label: "Files", icon: Files, end: true, priv: "files.view" },
  { to: "/recent", label: "Recent", icon: Clock, end: false, priv: "files.view" },
  { to: "/favorites", label: "Favorites", icon: Star, end: false, priv: "files.view" },
  { to: "/shared", label: "Shared", icon: Share2, end: false, priv: "files.view" },
  { to: "/links", label: "Public links", icon: Link2, end: false, priv: "links" },
  { to: "/requests", label: "Upload requests", icon: Inbox, end: false, priv: "files.upload" },
  { to: "/transfers", label: "Transfers", icon: ArrowUpDown, end: false, priv: "files.view" },
  { to: "/trash", label: "Recycle bin", icon: Trash2, end: false, priv: "files.delete" },
  { to: "/pool", label: "Storage Pool", icon: HardDrive, end: false, priv: "files.view" },
  { to: "/keys", label: "API Keys", icon: KeySquare, end: false, priv: "files.view" },
  { to: "/providers", label: "Providers", icon: Plug, end: false, priv: "providers.manage" },
  { to: "/users", label: "Users", icon: Users, end: false, priv: "users.manage" },
  { to: "/roles", label: "Roles", icon: Shield, end: false, priv: "roles.manage" },
];

// Below this width (Tailwind's lg) the sidebar is a drawer, so phones and
// tablets get the full width for content.
const DRAWER_BELOW = 1024;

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
      const found = nav.querySelector<HTMLElement>('a[aria-current="page"]');
      // A hidden nav (the desktop sidebar on a phone) has nothing to measure.
      const active = found && found.offsetParent !== null ? found : null;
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

/** The logo and product name, as shown at the top of the navigation. */
function Brand() {
  return (
    <div className="flex items-center gap-2">
      <Logo brand className="h-7 w-7" />
      <span className="text-base font-semibold tracking-tight">UniDisk</span>
    </div>
  );
}

/**
 * SidebarBody is the navigation and the account footer, shared by the
 * desktop sidebar and the phone drawer.
 */
function SidebarBody({ light, toggle, version, waiting, onNavigate }: {
  light: boolean; toggle: () => void; version: string; waiting: number; onNavigate?: () => void;
}) {
  const { user, logout, can } = useAuth();
  const navigate = useNavigate();
  const visibleNav = nav.filter((item) => (item.priv === "links" ? seesLinks(can) : can(item.priv)))
    .map((item) => (item.to === "/pool" && !seesPool(can) ? { ...item, label: "My storage" } : item));
  const pill = useNavPill(useLocation().pathname, visibleNav.map((i) => i.to).join(" "));
  const navRef = pill.ref;

  return (
    <>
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
            onClick={onNavigate}
            className={({ isActive }) =>
              cn(
                "group relative flex items-center gap-3 rounded-md px-3 py-2.5 text-sm font-medium transition-colors duration-150 focus-visible:outline-none focus-visible:ring-1 focus-visible:ring-ring lg:py-2",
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
                {item.to === "/requests" && waiting > 0 && (
                  <span className="ml-auto rounded-full bg-brand/15 px-2 text-xs leading-5 tabular-nums text-brand" title={`${waiting} to review`}>
                    {waiting > 99 ? "99+" : waiting}
                    <span className="sr-only"> to review</span>
                  </span>
                )}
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
          <Button variant="ghost" size="icon" className="h-10 w-10 lg:h-7 lg:w-7" onClick={toggle} title="Toggle theme" aria-label="Toggle theme">
            {light ? <Moon className="h-4 w-4" /> : <Sun className="h-4 w-4" />}
          </Button>
        </div>
        <NavLink
          to="/account"
          onClick={onNavigate}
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
        <Button variant="outline" size="sm" className="w-full justify-start" onClick={() => { logout(); navigate("/"); /* the next person starts fresh */ }}>
          <LogOut className="h-4 w-4" />
          Sign out
        </Button>
        <Version version={version} />
      </div>
    </>
  );
}

/** Version says which release is running, with a link to its notes. */
function Version({ version }: { version: string }) {
  const notes = releaseNotes(version);
  // Keeps its place while loading.
  if (!notes) {
    return <p className="min-h-4 px-1 text-[11px] text-muted-foreground">{version && `UniDisk ${version}`}</p>;
  }
  return (
    <p className="min-h-4 px-1 text-[11px]">
      <a
        href={notes}
        target="_blank"
        rel="noreferrer"
        title="Release notes"
        className="text-muted-foreground hover:text-foreground hover:underline"
      >
        UniDisk {version}
      </a>
    </p>
  );
}

export function AppLayout({ children }: { children: ReactNode }) {
  const { light, toggle } = useTheme();
  const { pathname } = useLocation();
  const waiting = useWaitingFiles(useAuth().can("files.upload"), pathname);
  const [menuOpen, setMenuOpen] = useState(false);
  const [version, setVersion] = useState("");
  useEffect(() => {
    api.version().then((v) => setVersion(v.version)).catch(() => {}); // only informative
  }, []);

  // Going to another page closes the phone menu.
  useEffect(() => setMenuOpen(false), [pathname]);
  // So does growing past the breakpoint (rotating a tablet), where the
  // sidebar takes over and the menu button disappears.
  useEffect(() => {
    const mq = window.matchMedia(`(min-width: ${DRAWER_BELOW}px)`);
    const onChange = () => mq.matches && setMenuOpen(false);
    mq.addEventListener("change", onChange);
    return () => mq.removeEventListener("change", onChange);
  }, []);

  return (
    <div className="flex h-screen overflow-hidden bg-background supports-[height:100dvh]:h-dvh">
      <aside className="hidden w-60 shrink-0 flex-col overflow-y-auto border-r lg:flex">
        <div className="flex h-14 items-center border-b px-5">
          <Brand />
        </div>
        <SidebarBody light={light} toggle={toggle} version={version} waiting={waiting} />
      </aside>

      <div className="flex min-w-0 flex-1 flex-col">
        {/* Phone: a slim bar with the menu; the sidebar becomes a drawer. */}
        <header className="flex h-14 shrink-0 items-center gap-2 border-b px-2 lg:hidden">
          <Sheet open={menuOpen} onOpenChange={setMenuOpen}>
            <SheetTrigger asChild>
              <Button variant="ghost" size="icon" className="relative" aria-label={waiting > 0 ? `Open menu, ${waiting} to review` : "Open menu"}>
                <Menu className="h-5 w-5" />
                {waiting > 0 && <span aria-hidden className="absolute right-1.5 top-1.5 h-2 w-2 rounded-full bg-brand" />}
              </Button>
            </SheetTrigger>
            <SheetContent aria-describedby={undefined}>
              <SheetTitle className="sr-only">Navigation</SheetTitle>
              <div className="flex h-14 shrink-0 items-center border-b px-5">
                <Brand />
              </div>
              <SidebarBody light={light} toggle={toggle} version={version} waiting={waiting} onNavigate={() => setMenuOpen(false)} />
            </SheetContent>
          </Sheet>
          <Brand />
        </header>

        <main className="flex flex-1 flex-col overflow-y-auto">
          <DemoBanner />
          <div className="animate-page-in mx-auto w-full max-w-5xl px-4 py-6 sm:px-8 sm:py-8">
            <UploadCard />
            {children}
          </div>
        </main>
      </div>
    </div>
  );
}
