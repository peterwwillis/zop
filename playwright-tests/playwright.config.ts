import { defineConfig, devices } from '@playwright/test';

const wsUri = process.env.PLAYWRIGHT_WS_URI;
const baseURL = process.env.ZOP_WEB_URL || 'http://localhost:8080';

if (!wsUri) {
  console.error('ERROR: PLAYWRIGHT_WS_URI is not set.');
  console.error('Please set it to the Playwright browser server WebSocket endpoint.');
  console.error('Example: export PLAYWRIGHT_WS_URI="ws://localhost:9222/ws"');
  process.exit(1);
}

export default defineConfig({
  testDir: './tests',
  fullyParallel: false,
  forbidOnly: !!process.env.CI,
  retries: process.env.CI ? 2 : 0,
  workers: 1,
  reporter: 'list',
  use: {
    baseURL,
    screenshot: 'on',
    screenshotPath: './screenshots/',
    trace: 'on-first-retry',
    connectOptions: {
      wsEndpoint: wsUri,
    },
  },
  projects: [
    // Logs in once and saves the session cookie so every test reuses ONE
    // server-side per-user controller instead of forcing a fresh controller
    // (and TTS model load) per login — dozens of logins OOM the container.
    { name: 'setup', testMatch: /auth\.setup\.ts/ },
    {
      name: 'chromium',
      use: { ...devices['Desktop Chrome'], storageState: '.auth/user.json' },
      dependencies: ['setup'],
    },
  ],
});
