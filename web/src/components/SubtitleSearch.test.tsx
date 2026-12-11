import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/preact';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { json, noContent, routedFetch } from '../test/fakes';
import { NO_RESULTS, SubtitleSearch } from './SubtitleSearch';

afterEach(cleanup);

const results = {
  subtitles: [
    { id: 'p/1', name: 'Heat.1995.1080p', provider: 'OpenSubtitles', format: 'srt', downloads: 4200, hash_match: true },
    { id: 'p2', name: 'Heat', provider: 'OpenSubtitles', format: 'ass' },
  ],
};

describe('SubtitleSearch', () => {
  it('searches in the starting language, lists results with a hash-match badge, and downloads one', async () => {
    const f = routedFetch({
      'GET /api/v1/items/src%3Afilm/subtitles/search': () => json(200, results),
      'POST /api/v1/items/src%3Afilm/subtitles/*': () => noContent(),
    });
    const onRestart = vi.fn();
    render(<SubtitleSearch itemRef="src:film" language="spa" client={f.client} onClose={vi.fn()} onRestart={onRestart} />);
    expect((screen.getByRole('combobox', { name: 'Language' }) as HTMLSelectElement).value).toBe('spa');
    const list = await screen.findByRole('list', { name: 'Subtitle results' });
    expect(f.calls[0]!.url).toBe('/api/v1/items/src%3Afilm/subtitles/search?language=spa');
    expect(list.querySelectorAll('li')).toHaveLength(2);
    expect(list.textContent).toContain('OpenSubtitles · SRT · 4,200 downloads');
    expect(list.textContent).toContain('Hash match');
    expect(list.querySelectorAll('li')[1]!.textContent).not.toContain('Hash match');
    expect(screen.getByRole('status').textContent).toBe('2 subtitles found.');

    // The ID is escaped into the path.
    fireEvent.click(screen.getByRole('button', { name: 'Download Heat.1995.1080p' }));
    await waitFor(() => expect(screen.getByRole('status').textContent).toBe('Downloaded Heat.1995.1080p. Jellyfin keeps it with this title.'));
    expect(f.calls[1]).toMatchObject({ method: 'POST', url: '/api/v1/items/src%3Afilm/subtitles/p%2F1' });

    fireEvent.click(screen.getByRole('button', { name: 'Restart with these subtitles' }));
    expect(onRestart).toHaveBeenCalledWith('spa');
  });

  it('searches again in the language picked', async () => {
    const f = routedFetch({ 'GET /api/v1/items/f/subtitles/search': () => json(200, results) });
    render(<SubtitleSearch itemRef="f" language="eng" client={f.client} onClose={vi.fn()} />);
    await screen.findByRole('list', { name: 'Subtitle results' });
    fireEvent.change(screen.getByRole('combobox', { name: 'Language' }), { target: { value: 'fre' } });
    fireEvent.click(screen.getByRole('button', { name: 'Search' }));
    await waitFor(() => expect(f.calls).toHaveLength(2));
    expect(f.calls[1]!.url).toBe('/api/v1/items/f/subtitles/search?language=fre');
  });

  it('says what to do when there are no results, and what failed', async () => {
    let answer = () => json(200, { subtitles: [] });
    const f = routedFetch({ 'GET /api/v1/items/f/subtitles/search': () => answer() });
    render(<SubtitleSearch itemRef="f" language="eng" client={f.client} onClose={vi.fn()} />);
    await waitFor(() => expect(screen.getByRole('status').textContent).toBe(NO_RESULTS));
    expect(screen.queryByRole('list')).toBeNull();
    for (const [res, text] of [
      [() => json(429, { error: { code: 'rate_limited', message: 'x' } }), 'Too many requests. Wait a moment and try again.'],
      [() => json(404, { error: { code: 'subtitle_search_unavailable', message: 'x' } }), "This title's source can't search for subtitles."],
      [() => json(502, { error: { code: 'source_unavailable', message: 'x' } }), "Couldn't search for subtitles. Try again later."],
    ] as const) {
      answer = res as typeof answer;
      fireEvent.click(screen.getByRole('button', { name: 'Search' }));
      await waitFor(() => expect(screen.getByRole('status').textContent).toBe(text));
    }
  });

  it('is a dialog that takes focus, keeps Tab inside, and closes on Escape without the player seeing keys', async () => {
    const f = routedFetch({ 'GET /api/v1/items/f/subtitles/search': () => json(200, results) });
    const onClose = vi.fn();
    const seen = vi.fn();
    window.addEventListener('keydown', seen);
    render(<SubtitleSearch itemRef="f" language="eng" client={f.client} onClose={onClose} />);
    const dialog = screen.getByRole('dialog', { name: 'Search for subtitles' });
    expect(dialog.getAttribute('aria-modal')).toBe('true');
    expect(document.activeElement).toBe(screen.getByRole('combobox', { name: 'Language' }));
    await screen.findByRole('list', { name: 'Subtitle results' });

    const buttons = Array.from(dialog.querySelectorAll<HTMLElement>('button:not([disabled]),select'));
    buttons[buttons.length - 1]!.focus();
    fireEvent.keyDown(document.activeElement!, { key: 'Tab' });
    expect(document.activeElement).toBe(buttons[0]);
    fireEvent.keyDown(buttons[0]!, { key: 'Tab', shiftKey: true });
    expect(document.activeElement).toBe(buttons[buttons.length - 1]);

    fireEvent.keyDown(dialog, { key: 'ArrowRight' });
    fireEvent.keyDown(dialog, { key: 'Escape' });
    expect(onClose).toHaveBeenCalledTimes(1);
    expect(seen).not.toHaveBeenCalled();
    window.removeEventListener('keydown', seen);
  });

  it('keeps the focused language list enabled while the first search runs', async () => {
    let answer: (r: Response) => void = () => {};
    const f = routedFetch({ 'GET /api/v1/items/f/subtitles/search': () => new Promise<Response>((r) => (answer = r)) });
    render(<SubtitleSearch itemRef="f" language="eng" client={f.client} onClose={() => {}} />);
    const select = screen.getByRole('combobox', { name: 'Language' }) as HTMLSelectElement;
    // A disabled select would drop the focus to the page, where Back closes the player.
    expect(document.activeElement).toBe(select);
    expect(select.disabled).toBe(false);
    expect(select.getAttribute('aria-disabled')).toBe('true');
    answer(json(200, results));
    await screen.findByRole('list', { name: 'Subtitle results' });
    expect(select.getAttribute('aria-disabled')).toBe('false');
  });
});
