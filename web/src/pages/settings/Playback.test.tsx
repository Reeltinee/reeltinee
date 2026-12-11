import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/preact';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { api, ApiError } from '../../api/client';
import { DEFAULTS, forgetPrefs, prefs } from '../../lib/prefs';
import { newPlayerWanted } from '../../lib/webgpu';
import { givePrefs } from '../../test/prefs';
import { PlaybackSection } from './Playback';
import { AXE_TIMEOUT, expectAccessible } from '../../test/axe';

beforeEach(() => {
  localStorage.clear();
  forgetPrefs();
});
afterEach(() => {
  act(() => cleanup());
  vi.restoreAllMocks();
  forgetPrefs();
  localStorage.clear();
});

/** The server keeping whatever it is sent. */
const keeps = () => vi.spyOn(api, 'patch').mockImplementation(async (_p, body) => ({ ...prefs(), ...(body as object) }));

describe('Settings, Playback', () => {
  it('shows the preferences in force', async () => {
    await givePrefs({ audio_language: 'fre', max_height: 720, data_saver: true });
    render(<PlaybackSection />);
    expect((screen.getByLabelText('Preferred audio language') as HTMLSelectElement).value).toBe('fre');
    // Skips are fixed at 10 s back and 30 s forward: no setting.
    expect(screen.queryByText('Skip buttons jump')).toBeNull();
    expect((screen.getByLabelText('Quality') as HTMLSelectElement).value).toBe('720');
    expect(screen.getByRole('switch', { name: 'Data saver' }).getAttribute('aria-checked')).toBe('true');
    expect(screen.getByRole('switch', { name: 'Play the next episode automatically' }).getAttribute('aria-checked')).toBe('true');
    // Subtitles are off: no language to choose.
    expect(screen.queryByLabelText('Subtitle language')).toBeNull();
    // Member text never says "transcode".
    expect(document.body.textContent).not.toMatch(/transcod/i);
  });

  it('has no accessibility violations axe can find, subtitles on', async () => {
    await givePrefs({ subtitles: 'on', subtitle_language: 'eng' });
    render(<PlaybackSection />);
    await screen.findByLabelText('Subtitle language');
    await expectAccessible();
  }, AXE_TIMEOUT);

  it('saves a change as it is made, and says so', async () => {
    await givePrefs();
    const patch = keeps();
    render(<PlaybackSection />);
    fireEvent.click(screen.getByRole('switch', { name: 'Play the next episode automatically' }));
    expect(patch).toHaveBeenLastCalledWith('/me/preferences', { autoplay_next: false });
    await waitFor(() => expect(screen.getByRole('status').textContent).toBe('Saved'));
    expect(screen.getByRole('switch', { name: 'Play the next episode automatically' }).getAttribute('aria-checked')).toBe('false');
    fireEvent.change(screen.getByLabelText('Quality'), { target: { value: '1080' } });
    expect(patch).toHaveBeenLastCalledWith('/me/preferences', { max_height: 1080 });
  });

  it('turns subtitles on in a language, which can then be changed', async () => {
    await givePrefs({ audio_language: 'spa' });
    const patch = keeps();
    render(<PlaybackSection />);
    fireEvent.click(screen.getByRole('radio', { name: 'On' }));
    expect(patch).toHaveBeenCalledWith('/me/preferences', { subtitles: 'on', subtitle_language: 'spa' });
    const lang = (await screen.findByLabelText('Subtitle language')) as HTMLSelectElement;
    expect(lang.value).toBe('spa');
    fireEvent.change(lang, { target: { value: 'eng' } });
    expect(patch).toHaveBeenLastCalledWith('/me/preferences', { subtitle_language: 'eng' });
  });

  it('puts a refused change back and shows why', async () => {
    await givePrefs();
    vi.spyOn(api, 'patch').mockRejectedValue(new ApiError(503, 'busy', 'the server is busy'));
    render(<PlaybackSection />);
    fireEvent.click(screen.getByRole('switch', { name: 'Data saver' }));
    expect(screen.getByRole('switch', { name: 'Data saver' }).getAttribute('aria-checked')).toBe('true');
    await waitFor(() => expect(screen.getByRole('alert').textContent).toContain("Couldn't save that change."));
    expect(screen.getByRole('switch', { name: 'Data saver' }).getAttribute('aria-checked')).toBe('false');
    expect(prefs().data_saver).toBe(DEFAULTS.data_saver);
  });

  it("keeps this device's quality limit in this browser only", async () => {
    await givePrefs();
    const patch = keeps();
    render(<PlaybackSection />);
    const device = screen.getByLabelText('On this device') as HTMLSelectElement;
    expect(device.value).toBe('');
    fireEvent.change(device, { target: { value: '480' } });
    expect(localStorage.getItem('reeltinee.maxHeight')).toBe('480');
    fireEvent.change(device, { target: { value: '' } });
    expect(localStorage.getItem('reeltinee.maxHeight')).toBeNull();
    expect(patch).not.toHaveBeenCalled();
  });

  it("switches to the browser's player for the account and this browser", async () => {
    await givePrefs();
    const patch = keeps();
    render(<PlaybackSection />);
    const toggle = screen.getByRole('switch', { name: "Use the browser's built-in player" });
    // Off (Reeltinee's engine) for an account that never chose.
    expect(toggle.getAttribute('aria-checked')).toBe('false');
    fireEvent.click(toggle);
    expect(patch).toHaveBeenCalledWith('/me/preferences', { new_player: false });
    expect(newPlayerWanted()).toBe(false);
  });
});

describe('Settings, Playback, how subtitles look', () => {
  it("keeps this browser's subtitle size and background, and previews them", async () => {
    await givePrefs();
    const patch = keeps();
    render(<PlaybackSection />);
    const size = screen.getByLabelText('Subtitle size') as HTMLSelectElement;
    const bg = screen.getByLabelText('Subtitle background') as HTMLSelectElement;
    expect(size.value).toBe('medium');
    expect(bg.value).toBe('translucent');
    expect(Array.from(size.options, (o) => o.text)).toEqual(['Small', 'Medium', 'Large', 'Extra large']);
    expect(Array.from(bg.options, (o) => o.text)).toEqual(['None, with a shadow', 'Translucent box', 'Solid box']);
    const sample = () => screen.getByTestId('subtitle-preview').querySelector('p')!;
    expect(sample().getAttribute('data-sub-size')).toBe('medium');

    fireEvent.change(size, { target: { value: 'large' } });
    fireEvent.change(bg, { target: { value: 'shadow' } });
    expect(JSON.parse(localStorage.getItem('reeltinee.subtitleStyle')!)).toEqual({ size: 'large', background: 'shadow' });
    expect(sample().getAttribute('data-sub-size')).toBe('large');
    expect(sample().getAttribute('data-sub-bg')).toBe('shadow');
    // It is this browser's, not the account's.
    expect(patch).not.toHaveBeenCalled();
  });

  it('shows what this browser kept', async () => {
    localStorage.setItem('reeltinee.subtitleStyle', '{"size":"small","background":"solid"}');
    await givePrefs();
    render(<PlaybackSection />);
    expect((screen.getByLabelText('Subtitle size') as HTMLSelectElement).value).toBe('small');
    expect((screen.getByLabelText('Subtitle background') as HTMLSelectElement).value).toBe('solid');
  });
});
