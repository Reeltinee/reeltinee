// An axe-core accessibility check for the page tests: expectAccessible
// fails with each violation's rule, impact and the elements it found.
// Rules jsdom can't evaluate are off (below); everything else axe checks
// at WCAG 2.x A and AA, and its best practices, is in.

import axe from 'axe-core';
import { expect } from 'vitest';

const OPTIONS: axe.RunOptions = {
  // Only violations are read: skipping the passes' details halves the work.
  resultTypes: ['violations'],
  rules: {
    // jsdom does no layout and paints nothing: axe can't read a rendered
    // color, so it would only guess (or flag everything as needing review).
    // The themes' contrast is checked by the brand's own tool (brand/reeltinee.json says which).
    'color-contrast': { enabled: false },
    'color-contrast-enhanced': { enabled: false },
    // Off for a fragment: a test renders one page or component, not the
    // whole document with its <title>, <main> and lang (index.html and
    // App.tsx give those).
    'document-title': { enabled: false },
    'html-has-lang': { enabled: false },
    'landmark-one-main': { enabled: false },
    region: { enabled: false },
    'page-has-heading-one': { enabled: false },
  },
};

/** Fails the test on any axe violation in root (the document by default). */
export async function expectAccessible(root: Element | Document = document) {
  const r = await axe.run(root, OPTIONS);
  const found = r.violations.map(
    (v) => `${v.id} (${v.impact ?? 'n/a'}): ${v.help}\n` + v.nodes.map((n) => '  ' + n.target.join(' ') + '\n    ' + n.html.slice(0, 200)).join('\n'),
  );
  expect(found, found.join('\n')).toEqual([]);
}

/**
 * A test's time limit with an axe check in it: axe reads every element,
 * which on a busy machine running every file at once can pass vitest's 5 s.
 */
export const AXE_TIMEOUT = 20_000;
