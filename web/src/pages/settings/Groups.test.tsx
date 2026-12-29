import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/preact';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { api } from '../../api/client';
import type { Group } from '../../api/types';
import { GroupsSection } from './Groups';

const group: Group = { id: 'g1', name: 'kids', oidc_group: '', created_at: '', members: [], policy: { sources: ['*'] } };
const source = { id: 's', name: 'Src', kind: 'jellyfin' };

function renderGroups(g: Group) {
  render(<GroupsSection groups={[g]} setGroups={() => {}} sources={[]} kinds={['jellyfin']} users={[]} error={null} />);
}

afterEach(() => {
  act(() => cleanup());
  vi.restoreAllMocks();
});

describe('Groups kids profile', () => {
  it('shows the rating, unrated and category controls only while the switch is on, and saves them', async () => {
    vi.spyOn(api, 'get').mockImplementation(async (path: string) => {
      if (path.startsWith('/categories')) {
        return { categories: [{ id: 'a', kind: 'channel', name: 'Cartoons', items: 3, source }, { id: 'b', kind: 'channel', name: 'News', items: 2, source }] };
      }
      return { policy: {} };
    });
    const patch = vi.spyOn(api, 'patch').mockResolvedValue(group);
    renderGroups(group);
    const row = screen.getByText('kids', { selector: 'span.font-medium' }).closest('details') as HTMLElement;
    expect(row.querySelector('select')).toBeNull();
    const sw = row.querySelector('input[role="switch"]') as HTMLInputElement;
    fireEvent.click(sw);
    const select = (await waitFor(() => {
      const el = row.querySelector('select');
      expect(el).not.toBeNull();
      return el;
    })) as HTMLSelectElement;
    expect(row.textContent).toContain('None checked means no live TV.');
    expect(Array.from(select.options).map((o) => o.textContent)).toEqual(['All ages', '7+', '10+', '13+', '16+']);
    fireEvent.change(select, { target: { value: '10' } });
    fireEvent.click(screen.getByLabelText('Allow titles without a rating'));
    fireEvent.click(await screen.findByLabelText('Cartoons'));
    fireEvent.click(row.querySelector('button[type="submit"]') as HTMLElement);
    await waitFor(() =>
      expect(patch).toHaveBeenCalledWith('/admin/groups/g1', {
        name: 'kids',
        oidc_group: '',
        policy: { sources: ['*'], kids: { max_age: 10, allow_unrated: true, live_categories: ['Cartoons'] } },
      }),
    );
  });
});
