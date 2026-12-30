import { defineConfig, devices } from "@playwright/test";

export default defineConfig({
  testDir: "tests",
  fullyParallel: true,
  forbidOnly: !!process.env.CI,
  reporter: "list",
  // Without this, a check of the contrast can see a color in the middle of its transition.
  use: { baseURL: "http://127.0.0.1:4173", trace: "retain-on-failure", contextOptions: { reducedMotion: "reduce" } },
  webServer: { command: "npx vite preview --host 127.0.0.1 --port 4173 --strictPort", url: "http://127.0.0.1:4173" },
  projects: [
    { name: "desktop", testIgnore: "bonfire.spec.ts", use: { ...devices["Desktop Chrome"] } },
    { name: "phone", testIgnore: "bonfire.spec.ts", use: { ...devices["Pixel 7"], colorScheme: "dark" } },
    { name: "bonfire-desktop", use: { ...devices["Desktop Chrome"] } },
    { name: "bonfire-phone", use: { ...devices["Pixel 7"], colorScheme: "dark" } },
  ],
});
