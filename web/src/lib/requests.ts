// What upload requests say about themselves, and how many files wait.

import { useCallback, useEffect, useState } from "react";
import { api, type UploadRequest } from "./api";
import { moment } from "./links";

export function requestState(q: UploadRequest): string {
  switch (q.status) {
    case "revoked":
      return "Closed";
    case "expired":
      return `Ended ${moment(q.expires_at!)}`;
    case "full":
      return "Got all the files it takes";
    case "unavailable":
      if (q.folder_id === null) return "Not working: its folder was deleted for good";
      return q.folder_name ? "Not working: whoever made it can’t add to the folder now" : "Not working: the folder was deleted, or you can’t add to it now";
    default:
      return q.expires_at ? `Open until ${moment(q.expires_at)}` : "Open until you close it";
  }
}

const EVENT = "unidisk:reviewed";

/** Tells the menu that files were reviewed. */
export const reviewed = () => window.dispatchEvent(new Event(EVENT));

/** How many files wait for the user, asked again now and then and on every new page. */
export function useWaitingFiles(enabled: boolean, page: string): number {
  const [waiting, setWaiting] = useState(0);
  const ask = useCallback(() => {
    if (enabled && !document.hidden) api.waitingFiles().then((r) => setWaiting(r.waiting), () => {}); // only informative
  }, [enabled]);
  useEffect(() => ask(), [ask, page]);
  useEffect(() => {
    const timer = setInterval(ask, 60_000);
    window.addEventListener(EVENT, ask);
    document.addEventListener("visibilitychange", ask);
    return () => {
      clearInterval(timer);
      window.removeEventListener(EVENT, ask);
      document.removeEventListener("visibilitychange", ask);
    };
  }, [ask]);
  return enabled ? waiting : 0;
}
