import { defineConfig, devices } from "@playwright/test";

// End-to-end UI tests. By default they run against the demo build (no
// backend needed): `npm run build:demo && npm run test:e2e`. The demo serves
// the same API shapes in the browser, including discovery.
const PORT = 4180;

export default defineConfig({
  testDir: "e2e",
  // Every test has its own browser storage, and the demo keeps all state there.
  fullyParallel: true,
  timeout: 30_000,
  retries: process.env.CI ? 1 : 0,
  reporter: process.env.CI ? [["list"], ["html", { open: "never" }]] : "list",
  use: {
    baseURL: `http://localhost:${PORT}/UniDisk/`,
    trace: "retain-on-failure",
    ...devices["Desktop Chrome"],
  },
  webServer: {
    command: `npx vite preview --port ${PORT} --strictPort --base /UniDisk/`,
    url: `http://localhost:${PORT}/UniDisk/`,
    reuseExistingServer: !process.env.CI,
    timeout: 60_000,
  },
});
