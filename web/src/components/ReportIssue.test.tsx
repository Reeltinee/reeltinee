import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/preact';
import { afterEach, describe, expect, it } from 'vitest';
import { json, routedFetch } from '../test/fakes';
import { ReportIssue } from './ReportIssue';

afterEach(cleanup);

describe('ReportIssue', () => {
  it('submits the selected kind and trimmed message', async () => {
    const f = routedFetch({ 'POST /api/v1/items/*': () => json(201, { ok: true }) });
    render(<ReportIssue itemRef="src:film" client={f.client} />);
    fireEvent.click(screen.getByRole('button', { name: 'Report a problem' }));
    fireEvent.click(screen.getByRole('button', { name: 'Subtitles' }));
    const message = screen.getByRole('textbox', { name: 'Message (optional)' });
    expect(message.getAttribute('maxlength')).toBe('500');
    fireEvent.input(message, { target: { value: '  Text is out of sync.  ' } });
    fireEvent.click(screen.getByRole('button', { name: 'Send report' }));
    expect((await screen.findByRole('status')).textContent).toBe('Thanks — reported.');
    expect(f.calls[0]).toMatchObject({
      url: '/api/v1/items/src%3Afilm/issue',
      body: { type: 'subtitles', message: 'Text is out of sync.' },
    });
  });

  it.each([
    [403, 'no_seerr_user', "Your account can't report problems yet."],
    [502, 'seerr_unavailable', "Couldn't send the report. Try again later."],
  ])('explains a failed report (HTTP %s)', async (status, code, message) => {
    const f = routedFetch({ 'POST /api/v1/items/*': () => json(status, { error: { code, message: 'error' } }) });
    render(<ReportIssue itemRef="src:film" client={f.client} />);
    fireEvent.click(screen.getByRole('button', { name: 'Report a problem' }));
    fireEvent.click(screen.getByRole('button', { name: 'Send report' }));
    await waitFor(() => expect(screen.getByRole('status').textContent).toBe(message));
  });
});
