import { act, cleanup, fireEvent, screen, waitFor } from '@testing-library/preact';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { json, routedFetch } from '../../../test/fakes';
import { decidedBy, NamesEditor, RuleEditor, SourceGroups } from './RulesTab';
import { adminChannel, renderAsAdmin } from './testing';

afterEach(() => {
  act(() => cleanup());
  vi.unstubAllGlobals();
  vi.restoreAllMocks();
});

const sources = [{ id: 's1', name: 'Provider', kind: 'xtream' } as never];

describe('the rule editor', () => {
  it('previews what a rule matches as it is written, then saves it', async () => {
    const r = routedFetch({
      'POST /api/v1/admin/channel-rules/preview': () =>
        json(200, { channels: 12, groups: 2, shown: 30, before: 18, sample: [adminChannel({ name: 'Quarry Sports', number: 200 })] }),
      'POST /api/v1/admin/channel-rules': (c) => json(201, { id: 'r1', position: 0, enabled: true, version: 1, matched: 12, ...(c.body as object) }),
    });
    vi.stubGlobal('fetch', r.fetch);
    const saved = vi.fn();
    renderAsAdmin(<RuleEditor rule={null} sources={sources} groups={[]} position={0} onClose={() => {}} onSaved={saved} />);
    expect(screen.getByText('Add a value to see which channels it matches.')).toBeTruthy();
    const value = screen.getByRole('textbox', { name: 'Condition 1 value' });
    fireEvent.input(value, { target: { value: 'Sports' } });
    fireEvent.keyDown(value, { key: 'Enter' });
    expect(await screen.findByText('Matches 12 channels in 2 groups', {}, { timeout: 2000 })).toBeTruthy();
    expect(screen.getByText('Quarry Sports')).toBeTruthy();
    const preview = r.calls.find((c) => c.url.endsWith('/preview'))!;
    expect(preview.body).toEqual({ position: 0, match: { all: [{ field: 'group', op: 'is', values: ['Sports'] }] }, action: { do: 'show' } });

    fireEvent.change(screen.getByRole('combobox', { name: 'Then' }), { target: { value: 'hide' } });
    fireEvent.click(screen.getByRole('button', { name: 'Add the rule' }));
    await waitFor(() => expect(saved).toHaveBeenCalled());
    const create = r.calls.find((c) => c.url === '/api/v1/admin/channel-rules')!;
    expect(create.body).toEqual({ enabled: true, match: { all: [{ field: 'group', op: 'is', values: ['Sports'] }] }, action: { do: 'hide' } });
  });

  it("shows the server's message for a bad pattern", async () => {
    const r = routedFetch({
      'POST /api/v1/admin/channel-rules/preview': () => json(400, { error: { code: 'bad_pattern', message: 'The pattern "(" is not valid.' } }),
    });
    vi.stubGlobal('fetch', r.fetch);
    renderAsAdmin(<RuleEditor rule={null} sources={sources} groups={[]} position={0} onClose={() => {}} onSaved={() => {}} />);
    fireEvent.change(screen.getByRole('combobox', { name: 'Condition 1 test' }), { target: { value: 'matches' } });
    const value = screen.getByRole('textbox', { name: 'Condition 1 value' });
    fireEvent.input(value, { target: { value: '(' } });
    fireEvent.keyDown(value, { key: 'Enter' });
    expect(await screen.findByRole('alert', {}, { timeout: 2000 })).toBeTruthy();
  });
});

describe('the channel names editor', () => {
  it('adds the common words and saves the whole list', async () => {
    const r = routedFetch({
      'GET /api/v1/admin/channel-names': () =>
        json(200, {
          strips: [{ id: 'n1', enabled: true, text: 'US|', place: 'prefix' }],
          suggested: [
            { enabled: true, text: 'US|', place: 'prefix' },
            { enabled: true, text: 'HD', place: 'suffix' },
          ],
          sample: [{ source: 's1', before: 'US| HARBOR NEWS HD', after: 'HARBOR NEWS HD' }],
        }),
      'PUT /api/v1/admin/channel-names': (c) => json(200, { ...(c.body as object), suggested: [], sample: [{ source: 's1', before: 'US| HARBOR NEWS HD', after: 'HARBOR NEWS' }] }),
    });
    vi.stubGlobal('fetch', r.fetch);
    renderAsAdmin(<NamesEditor sources={sources} />);
    expect(await screen.findByText('US| HARBOR NEWS HD')).toBeTruthy();
    expect((screen.getByRole('textbox', { name: 'Text 1' }) as HTMLInputElement).value).toBe('US|');
    fireEvent.click(screen.getByRole('button', { name: 'Add the common ones' }));
    expect((screen.getByRole('textbox', { name: 'Text 2' }) as HTMLInputElement).value).toBe('HD');
    expect(screen.queryByRole('button', { name: 'Add the common ones' })).toBeNull();
    fireEvent.change(screen.getByRole('combobox', { name: 'Where 2' }), { target: { value: 'anywhere' } });
    fireEvent.click(screen.getByRole('button', { name: 'Save names' }));
    await waitFor(() => expect(r.calls.some((c) => c.method === 'PUT')).toBe(true));
    expect(r.calls.find((c) => c.method === 'PUT')!.body).toEqual({
      strips: [
        { id: 'n1', enabled: true, text: 'US|', place: 'prefix' },
        { enabled: true, text: 'HD', place: 'anywhere' },
      ],
    });
    expect(await screen.findByText('HARBOR NEWS', { exact: false, selector: 'li' })).toBeTruthy();
    expect(screen.getByText('Saved.')).toBeTruthy();
  });
});

describe('the source groups', () => {
  const rule = (id: string) => ({ id, position: 0, enabled: true, match: { all: [] }, action: { do: 'hide' }, version: 1, matched: 0 }) as never;

  it('says what decides each group', async () => {
    const r = routedFetch({
      'GET /api/v1/admin/channel-groups/source': () =>
        json(200, {
          groups: [
            { ref: 's1:a', source: 's1', name: 'Adults', channels: 4, shown: 0, decided_by: 'rule:r2' },
            { ref: 's1:n', source: 's1', name: 'News', channels: 3, shown: 3, decided_by: 'source' },
            { ref: 's1:s', source: 's1', name: 'Sports', channels: 5, shown: 2, decided_by: 'mixed' },
          ],
        }),
    });
    vi.stubGlobal('fetch', r.fetch);
    renderAsAdmin(<SourceGroups sources={sources} rules={[rule('r1'), rule('r2')]} onRule={() => {}} onErr={() => {}} />);
    expect(screen.getByRole('columnheader', { name: 'Decided by' })).toBeTruthy();
    await screen.findByText('Adults', {}, { timeout: 2000 });
    const row = (name: string) => screen.getByText(name).closest('tr')!.textContent;
    expect(row('Adults')).toContain('Rule 2');
    expect(row('News')).toContain('Source default');
    expect(row('Sports')).toContain('Several');
  });

  it('names every kind of decider', () => {
    expect(decidedBy('rule:gone', [rule('r1')])).toBe('A deleted rule');
    expect(decidedBy('default', [])).toBe('Source default');
    expect(decidedBy('review', [])).toBe('Held for review');
    expect(decidedBy('edit', [])).toBe('Channel edits');
  });
});
