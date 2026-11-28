import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/preact';
import { afterEach, describe, expect, it } from 'vitest';
import { json, routedFetch } from '../../test/fakes';
import { AgentsSection, type AgentToken, type AgentsSetting } from './Agents';

const TOKEN: AgentToken = {
  id: 't1',
  name: 'Robin',
  user: { id: 'u1', username: 'ana' },
  can_record: true,
  per_minute: 60,
  source: 'env',
  created_at: '2026-11-20T10:00:00Z',
};

function setup(setting: AgentsSetting | null) {
  let current = setting;
  const f = routedFetch({
    'GET /api/v1/admin/agents': () => json(200, { agents: [TOKEN] }),
    'GET /api/v1/admin/users': () => json(200, { users: [] }),
    'GET /api/v1/admin/settings/agents': () => (current ? json(200, current) : json(404, { error: { code: 'not_found', message: 'not found' } })),
    'PUT /api/v1/admin/settings/agents': (c) => {
      const enabled = (c.body as { enabled: boolean | null }).enabled;
      current = { enabled: enabled ?? current!.default, default: current!.default, overridden: enabled !== null };
      return json(200, current);
    },
  });
  render(<AgentsSection client={f.client} />);
  return f;
}

afterEach(() => {
  act(() => cleanup());
});

describe('AgentsSection', () => {
  it('hides the tokens while agents are off, and turns them on', async () => {
    const f = setup({ enabled: false, default: false, overridden: false });
    const select = (await screen.findByLabelText('Let assistants use Reeltinee')) as HTMLSelectElement;
    expect(select.value).toBe('off');
    expect(screen.getByText(/Agents are off/)).toBeTruthy();
    expect(screen.queryByText('Robin')).toBeNull();
    expect(screen.queryByRole('button', { name: 'New token' })).toBeNull();
    fireEvent.change(select, { target: { value: 'on' } });
    await screen.findByText('Robin');
    expect(f.calls.find((c) => c.method === 'PUT')!.body).toEqual({ enabled: true });
    expect(screen.getByText('changed here')).toBeTruthy();
    fireEvent.click(screen.getByRole('button', { name: 'Reset' }));
    await waitFor(() => expect(screen.queryByText('Robin')).toBeNull());
    expect(f.calls.filter((c) => c.method === 'PUT').at(-1)!.body).toEqual({ enabled: null });
  });

  it('shows the tokens when on', async () => {
    setup({ enabled: true, default: true, overridden: false });
    await screen.findByText('Robin');
    expect(((await screen.findByLabelText('Let assistants use Reeltinee')) as HTMLSelectElement).value).toBe('on');
    expect(screen.getByText(/Deployment default: on/)).toBeTruthy();
  });

  it('keeps the tokens on a server without the setting', async () => {
    setup(null);
    await screen.findByText('Robin');
    expect(screen.queryByLabelText('Let assistants use Reeltinee')).toBeNull();
  });
});
