// An admin's view of a user, for the Users page's tests.

import type { AdminUser } from '../api/types';

export function user(over: Partial<AdminUser> = {}): AdminUser {
  return {
    id: 'u1',
    username: 'ann',
    display_name: '',
    email: '',
    admin: false,
    admin_flag: false,
    disabled: false,
    created_at: '2026-01-02T03:04:05Z',
    last_seen_at: null,
    sign_in: { password: true, oidc: false, devices: 0 },
    groups: [],
    ...over,
  };
}
