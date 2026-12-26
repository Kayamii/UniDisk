import { createServer, type IncomingMessage, type ServerResponse } from "node:http";
import type { AddressInfo } from "node:net";
import type { Page } from "@playwright/test";
import { APP_URL } from "../../playwright.config";

type Handler = (req: IncomingMessage, res: ServerResponse) => void;

export const json = (res: ServerResponse, status: number, body: unknown) => {
  res.writeHead(status, { "Content-Type": "application/json" });
  res.end(JSON.stringify(body));
};

export const node = (id: number, name: string, mime_type: string, size_bytes: number) => ({
  id, name, mime_type, size_bytes, parent_id: null, is_dir: false, origin: "managed", downloadable: true,
  owner: "me@test.local", access: "full", can_modify: true, created_at: "2026-12-01T10:00:00Z", updated_at: "2026-12-01T10:00:00Z",
});

/**
 * openApp opens the real app, signed in, with an API that holds these files and
 * answers other requests with handlers ("GET /api/files/1/download").
 * It returns the requests made to those.
 */
export async function openApp(page: Page, files: ReturnType<typeof node>[], handlers: Record<string, Handler>) {
  const seen: { route: string; headers: IncomingMessage["headers"] }[] = [];
  const user = { id: 1, email: "me@test.local", role: "Admin", must_change_password: false,
    privileges: ["files.view", "files.upload", "files.download", "files.delete"] };
  const server = createServer((req, res) => {
    const path = new URL(req.url!, "http://x").pathname;
    const route = `${req.method} ${path}`;
    if (handlers[route]) {
      seen.push({ route, headers: req.headers });
      handlers[route](req, res);
    } else if (path === "/api/auth/me") json(res, 200, user);
    else if (path === "/api/version") json(res, 200, { version: "test" });
    else if (path === "/api/settings") json(res, 200, {});
    else json(res, 200, path === "/api/files" ? files : []);
  });
  await new Promise<void>((r) => server.listen(0, "127.0.0.1", r));
  page.once("close", () => server.close());
  const { port } = server.address() as AddressInfo;
  await page.route((url) => url.pathname.startsWith("/api/"), (r) =>
    r.continue({ url: r.request().url().replace(new URL(APP_URL).origin, `http://127.0.0.1:${port}`) }));
  await page.addInitScript(() => localStorage.setItem("unidisk_token", "token"));
  await page.goto(APP_URL);
  return seen;
}
