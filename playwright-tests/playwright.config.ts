import { defineConfig, devices } from '@playwright/test';

/**
 * Playwright configuration for zop E2E tests.
 * Connects to a remote Playwright browser server via WebSocket.
 *
 * The remote browser is expected to be running in:
 *   mcr.microsoft.com/playwright:v1.58.2-noble
 *
 * Set PLAYWRIGHT_WS_URI to the WebSocket endpoint, e.g.:
 *   ws://localhost:9222/ws
 */

const wsUri = process.env.PLAYWRIGHT_WS_URI;

if (!wsUri) {
  console.error('ERROR: PLAYWRIGHT_WS_URI is not set.');
  console.error('Please set it to the Playwright browser server WebSocket endpoint.');
  console.error('Example: export PLAYWRIGHT_WS_URI="ws://localhost:9222/ws"');
  process.exit(1);
}

export default defineConfig({
  testDir: './tests',
  fullyParallel: true,
  forbidOnly: !!process.env.CI,
  retries: process.env.CI ? 2 : 0,
  workers: process.env.CI ? 1 : undefined,
  reporter: 'list',
  use: {
    baseURL: 'http://localhost:8080',
    trace: 'on-first-retry',
    // Connect to remote browser
    connectOptions: {
      wsEndpoint: wsUri,
    },
  },
  projects: [
    {
      name: 'chromium',
      use: { ...devices['Desktop Chrome'] },
    },
  ],
});
