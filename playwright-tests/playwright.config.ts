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
  fullyParallel: true,
  forbidOnly: !!process.env.CI,
  retries: process.env.CI ? 2 : 0,
  workers: process.env.CI ? 1 : undefined,
  reporter: 'list',
  use: {
    baseURL,
    trace: 'on-first-retry',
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
