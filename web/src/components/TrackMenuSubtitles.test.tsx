import { cleanup, fireEvent, render, screen } from '@testing-library/preact';
import { afterEach, describe, expect, it, vi } from 'vitest';
import type { SubtitleTrack } from '../api/types';
import { TrackMenu, type TrackMenuProps } from './TrackMenu';

afterEach(cleanup);

const subs: SubtitleTrack[] = [{ index: 3, label: 'English', language: 'eng', delivery: 'webvtt' }];

function menu(over: Partial<TrackMenuProps> = {}) {
  const props: TrackMenuProps = {
    audio: [],
    subtitles: subs,
    audioIndex: undefined,
    subtitleIndex: 3,
    buttonClass: 'b',
    onAudio: vi.fn(),
    onSubtitle: vi.fn(),
    ...over,
  };
  render(<TrackMenu {...props} />);
  fireEvent.click(screen.getByRole('button', { name: 'Subtitles' }));
  return props;
}

describe('TrackMenu, subtitle timing and search', () => {
  it('steps the subtitle timing by 0.1 s, resets it, and stays open for repeated presses', () => {
    const onChange = vi.fn();
    menu({ subtitleTiming: { offset: 0.3, onChange } });
    const group = screen.getByRole('group', { name: 'Subtitle timing' });
    expect(group.textContent).toContain('+0.3 s');
    fireEvent.click(screen.getByRole('menuitem', { name: 'Subtitles later by 0.1 seconds' }));
    expect(onChange).toHaveBeenLastCalledWith(0.4);
    fireEvent.click(screen.getByRole('menuitem', { name: 'Subtitles earlier by 0.1 seconds' }));
    expect(onChange).toHaveBeenLastCalledWith(0.2);
    fireEvent.click(screen.getByRole('menuitem', { name: 'Reset' }));
    expect(onChange).toHaveBeenLastCalledWith(0);
    expect(screen.getByRole('group', { name: 'Subtitle timing' })).toBeTruthy();
  });

  it('stops at 10 s either way and has nothing to reset at 0', () => {
    menu({ subtitleTiming: { offset: 10, onChange: vi.fn() } });
    expect((screen.getByRole('menuitem', { name: 'Subtitles later by 0.1 seconds' }) as HTMLButtonElement).disabled).toBe(true);
    expect((screen.getByRole('menuitem', { name: 'Subtitles earlier by 0.1 seconds' }) as HTMLButtonElement).disabled).toBe(false);
    cleanup();
    menu({ subtitleTiming: { offset: 0, onChange: vi.fn() } });
    expect((screen.getByRole('menuitem', { name: 'Reset' }) as HTMLButtonElement).disabled).toBe(true);
  });

  it('offers no timing without it (a burned-in subtitle) and no audio delay', () => {
    menu();
    expect(screen.queryByRole('group', { name: 'Subtitle timing' })).toBeNull();
    expect(screen.queryByText(/audio delay/i)).toBeNull();
  });

  it('closes the menu and opens the search from "Search for subtitles…"', () => {
    const onSearch = vi.fn();
    menu({ onSearch });
    fireEvent.click(screen.getByRole('menuitem', { name: 'Search for subtitles…' }));
    expect(onSearch).toHaveBeenCalledTimes(1);
    expect(screen.queryByRole('menu')).toBeNull();
  });

  it('offers the subtitles button for search alone, when the title has no subtitles', () => {
    menu({ subtitles: [], subtitleIndex: null, onSearch: vi.fn() });
    expect(screen.getByRole('menuitem', { name: 'Search for subtitles…' })).toBeTruthy();
  });
});
