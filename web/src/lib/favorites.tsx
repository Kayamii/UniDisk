import { createContext, useCallback, useContext, useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { toast } from "sonner";
import { api, ApiError, type FileNode } from "./api";

interface Favorites {
  isFavorite: (node: FileNode) => boolean;
  /** Changes it on screen at once and saves it; the last click counts. */
  toggle: (node: FileNode) => void;
  /** Forgets saved changes, which a list loaded from now on has. Resolves when the rest is saved; null if that's all. */
  settle: () => Promise<unknown> | null;
}

const Ctx = createContext<Favorites | null>(null);

/**
 * FavoritesProvider saves favorites. It lives above the pages, so a change
 * still being saved is known to the next list the user opens.
 */
export function FavoritesProvider({ children }: { children: ReactNode }) {
  // Changes made here, until a list that has them is loaded.
  const [changed, setChanged] = useState<ReadonlyMap<number, boolean>>(new Map());
  // What each item being saved should end up as.
  const wanted = useRef(new Map<number, boolean>());
  const saves = useRef(new Map<number, Promise<void>>());

  const mark = useCallback((id: number, on: boolean) => setChanged((m) => new Map(m).set(id, on)), []);
  const save = useCallback(async (id: number, before: boolean) => {
    let saved = before;
    try {
      for (let on = !before; on !== saved; on = wanted.current.get(id)!) {
        await api.setFavorite(id, on);
        saved = on;
      }
    } catch (e) {
      mark(id, saved);
      toast.error(saved ? "Couldn’t remove it from your favorites" : "Couldn’t add it to your favorites",
        { description: e instanceof ApiError ? e.message : undefined });
    } finally {
      wanted.current.delete(id);
      saves.current.delete(id);
    }
  }, [mark]);

  const settle = useCallback(() => {
    setChanged((m) => new Map([...m].filter(([id]) => saves.current.has(id))));
    return saves.current.size > 0 ? Promise.all(saves.current.values()) : null;
  }, []);

  const value = useMemo<Favorites>(() => {
    const isFavorite = (node: FileNode) => changed.get(node.id) ?? !!node.favorite;
    return {
      isFavorite,
      toggle: (node) => {
        const before = isFavorite(node);
        wanted.current.set(node.id, !before);
        mark(node.id, !before);
        if (!saves.current.has(node.id)) saves.current.set(node.id, save(node.id, before));
      },
      settle,
    };
  }, [changed, mark, save, settle]);
  return <Ctx.Provider value={value}>{children}</Ctx.Provider>;
}

/**
 * useFavorites gives a page of files the user's changes. If some are still
 * being saved when it opens, it's reloaded after that.
 */
export function useFavorites(reload: () => void) {
  const favorites = useContext(Ctx);
  if (!favorites) throw new Error("useFavorites needs a FavoritesProvider");
  const { settle } = favorites;
  const latest = useRef(reload);
  latest.current = reload;
  useEffect(() => {
    let left = false;
    void settle()?.then(() => { if (!left) latest.current(); });
    return () => { left = true; };
  }, [settle]);
  return favorites;
}
