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
  it('offers the three themes, Color Tiles chosen by default, and switches at once', () => {
    render(<AppearanceSection />);
    const tiles = screen.getByRole('radio', { name: 'Color Tiles' });
    const mcm = screen.getByRole('radio', { name: 'Mid-Century Modern' });
    const sunset = screen.getByRole('radio', { name: 'Sunset Matinee' });
    expect(tiles.getAttribute('aria-checked')).toBe('true');
    expect(mcm.getAttribute('aria-checked')).toBe('false');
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
    expect(screen.getByRole('link', { name: 'Bricolage Grotesque' }).getAttribute('href')).toBe('/licenses/BricolageGrotesque-OFL.txt');
  });
});
