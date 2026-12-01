// Runs before every test file (vite.config.ts's test.setupFiles).

import { afterAll, beforeEach } from 'vitest';
import { forgetPlayHistory } from '../lib/player';

// The player keeps what it learned of each item's plays for the page's
// life (its retries, the new player failing on it): each test starts
// without.
beforeEach(() => forgetPlayHistory());

// Preact runs effects, and since Preact 11 an unmounted component's effect
// cleanups too, after the next frame: on a requestAnimationFrame, with a
// 35 ms timeout as a fallback. If the file's jsdom is torn down with one
// pending, the timeout fires without jsdom and cancelAnimationFrame is
// missing. Outwaiting that timeout lets every pending frame finish first.
afterAll(() => new Promise<void>((resolve) => setTimeout(resolve, 50)));
