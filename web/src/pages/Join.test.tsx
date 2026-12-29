import { act, cleanup, fireEvent, render, screen } from '@testing-library/preact';
import { afterEach, expect, it, vi } from 'vitest';
import { Client } from '../api/client';
import { Join } from './Join';

afterEach(() => {
  cleanup();
  history.replaceState(null, '', '/');
});

function open() {
  history.replaceState(null, '', '/join');
  const client = new Client();
  const post = vi.spyOn(client, 'post').mockResolvedValue(undefined);
  render(<Join token="first" client={client} />);
  return post;
}

function follow(fragment: string) {
  history.replaceState(null, '', '/join' + fragment);
  fireEvent(window, new HashChangeEvent('hashchange'));
}

const username = () => screen.getByLabelText<HTMLInputElement>('New username');
const password = () => screen.getByLabelText<HTMLInputElement>(/New password/);
const submit = () => screen.getByRole<HTMLButtonElement>('button', { name: 'Create my login' });

function fill() {
  fireEvent.input(username(), { target: { value: 'river' } });
  fireEvent.input(password(), { target: { value: crypto.randomUUID() } });
}

it('keeps a draft on an empty fragment and submits only the new invitation after a second link', async () => {
  const post = open();
  fill();
  follow('');
  expect(username().value).toBe('river');
  follow('#second');
  expect(location.hash).toBe('');
  expect(username().value).toBe('');
  expect(password().value).toBe('');
  fill();
  fireEvent.click(submit());
  await screen.findByText(/Your login is ready/);
  expect(post).toHaveBeenCalledOnce();
  expect(post.mock.calls[0]?.[1]).toMatchObject({ token: 'second' });
});

it.each(['success', 'failure'])('ignores a late %s from the previous form', async (answer) => {
  const post = open();
  let finish!: () => void;
  const pending = new Promise<void>((resolve) => { finish = resolve; });
  post.mockImplementationOnce(async () => {
    await pending;
    if (answer === 'failure') throw new Error('Old response');
  });
  fill();
  fireEvent.click(submit());
  expect(submit().disabled).toBe(true);
  follow('#second');
  expect(submit().disabled).toBe(false);
  fireEvent.input(username(), { target: { value: 'lake' } });
  await act(async () => { finish(); await pending; });
  expect(username().value).toBe('lake');
  expect(screen.queryByRole('alert')).toBeNull();
  expect(screen.queryByText(/Your login is ready/)).toBeNull();
});

it('opens a fresh form when the same link is followed again after success', async () => {
  open();
  fill();
  fireEvent.click(submit());
  await screen.findByText(/Your login is ready/);
  follow('#first');
  expect(screen.queryByText(/Your login is ready/)).toBeNull();
  expect(username().value).toBe('');
  expect(location.hash).toBe('');
});

it('clears an error when retrying and when opening another invitation', async () => {
  open().mockRejectedValue(new Error('Name taken'));
  fill();
  fireEvent.click(submit());
  await screen.findByRole('alert');
  fireEvent.click(submit());
  expect(screen.queryByRole('alert')).toBeNull();
  await screen.findByRole('alert');
  follow('#second');
  expect(screen.queryByRole('alert')).toBeNull();
});
