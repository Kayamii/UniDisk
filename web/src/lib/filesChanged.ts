import { useEffect, useRef } from "react";

const EVENT = "unidisk:files-changed";

/** Tells the page that's open that files changed, whichever page that is by now. */
export function filesChanged() {
  window.dispatchEvent(new Event(EVENT));
}

export function useFilesChanged(refresh: () => void) {
  const latest = useRef(refresh);
  latest.current = refresh;
  useEffect(() => {
    const on = () => latest.current();
    window.addEventListener(EVENT, on);
    return () => window.removeEventListener(EVENT, on);
  }, []);
}
