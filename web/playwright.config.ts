import { defineConfig } from "@playwright/test";

// Locally this drives the installed Chrome (PW_CHANNEL=chrome) so no browser download is needed.
export default defineConfig({
  testDir: "e2e",
  timeout: 90_000,
  retries: process.env.CI ? 1 : 0,
  use: { baseURL: "http://localhost:4173", channel: process.env.PW_CHANNEL },
  webServer: [
    {
      command: "go run ./cmd/server",
      cwd: "..",
      url: "http://localhost:8080/api/health",
      timeout: 180_000,
      reuseExistingServer: !process.env.CI,
    },
    {
      command: "npm run build && npx vite preview --port 4173 --strictPort",
      url: "http://localhost:4173",
      timeout: 120_000,
      reuseExistingServer: !process.env.CI,
    },
  ],
});
