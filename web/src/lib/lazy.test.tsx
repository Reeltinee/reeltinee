import { act, cleanup, render, screen } from '@testing-library/preact';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { lazyPage } from './lazy';

afterEach(() => act(() => cleanup()));

function Hello({ name }: { name: string }) {
  return <p>Hello {name}</p>;
}

describe('lazyPage', () => {
  it('shows the page once its chunk arrives, and at once after that', async () => {
    const load = vi.fn(() => Promise.resolve(Hello));
    const Page = lazyPage(load);
    render(<Page name="Ada" />);
    expect(await screen.findByText('Hello Ada')).toBeTruthy();
    act(() => cleanup());
    render(<Page name="Grace" />);
    expect(screen.getByText('Hello Grace')).toBeTruthy();
    expect(load).toHaveBeenCalledTimes(1);
  });

  it('offers a reload when the chunk is gone, and asks again next time', async () => {
    const load = vi.fn<() => Promise<typeof Hello>>().mockRejectedValueOnce(new TypeError('Failed to fetch dynamically imported module')).mockResolvedValue(Hello);
    const Page = lazyPage(load);
    render(<Page name="Ada" />);
    expect((await screen.findByRole('alert')).textContent).toContain('may have been updated');
    expect(screen.getByRole('button', { name: 'Reload' })).toBeTruthy();
    act(() => cleanup());
    render(<Page name="Ada" />);
    expect(await screen.findByText('Hello Ada')).toBeTruthy();
    expect(load).toHaveBeenCalledTimes(2);
  });

  it('preloads once, shared with the page', async () => {
    const load = vi.fn(() => Promise.resolve(Hello));
    const Page = lazyPage(load);
    await Page.preload();
    render(<Page name="Ada" />);
    expect(screen.getByText('Hello Ada')).toBeTruthy();
    expect(load).toHaveBeenCalledTimes(1);
  });
});
