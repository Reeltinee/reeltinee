import { act, cleanup, fireEvent, render, screen } from '@testing-library/preact';
import { afterEach, describe, expect, it } from 'vitest';
import { THEME_KEY } from '../../brand/theme';
import { AppearanceSection } from './Appearance';
import { AXE_TIMEOUT, expectAccessible } from '../../test/axe';

afterEach(() => {
  act(() => cleanup());
  localStorage.clear();
  delete document.documentElement.dataset.theme;
});

describe('Appearance', () => {
  it('offers the two themes, Mid-Century Modern chosen by default, and switches at once', () => {
    render(<AppearanceSection />);
    const mcm = screen.getByRole('radio', { name: 'Mid-Century Modern' });
    const sunset = screen.getByRole('radio', { name: 'Sunset Matinee' });
    expect(mcm.getAttribute('aria-checked')).toBe('true');
    expect(sunset.getAttribute('aria-checked')).toBe('false');

    fireEvent.click(sunset);
    expect(sunset.getAttribute('aria-checked')).toBe('true');
    expect(document.documentElement.dataset.theme).toBe('sunsetMatinee');
    expect(localStorage.getItem(THEME_KEY)).toBe('sunsetMatinee');

    // Arrow keys move the choice, as in any radio group.
    fireEvent.keyDown(sunset, { key: 'ArrowLeft' });
    expect(mcm.getAttribute('aria-checked')).toBe('true');
    expect(document.activeElement).toBe(mcm);
    expect(document.documentElement.dataset.theme).toBe('midCenturyModern');
  });

  it('has no accessibility violations axe can find', async () => {
    render(<AppearanceSection />);
    await expectAccessible();
  }, AXE_TIMEOUT);

  it('links the typefaces’ licenses', () => {
    render(<AppearanceSection />);
    expect(screen.getByRole('link', { name: 'Barlow Condensed' }).getAttribute('href')).toBe('/licenses/Barlow-Condensed-OFL.txt');
    expect(screen.getByRole('link', { name: 'DM Sans' }).getAttribute('href')).toBe('/licenses/DM-Sans-OFL.txt');
  });
});
