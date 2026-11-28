import { describe, expect, it } from 'vitest';
import { user } from '../../test/users';
import { adminSource, describeSignIn, enabledAdmins, passwordProblem, profileChanges, profileProblem, upsertUser, usernameProblem } from './users';


describe('users', () => {
  it('checks usernames as the server does', () => {
    expect(usernameProblem('ann.b_c-1')).toBe('');
    expect(usernameProblem('Ann')).toBe('');
    expect(usernameProblem('')).not.toBe('');
    expect(usernameProblem('has space')).not.toBe('');
    expect(usernameProblem('zoë')).not.toBe('');
    expect(usernameProblem('a'.repeat(65))).not.toBe('');
  });
  it('checks password lengths in bytes', () => {
    expect(passwordProblem('1234567')).toContain('at least 8');
    expect(passwordProblem('12345678')).toBe('');
    expect(passwordProblem('éééé')).toBe(''); // 8 bytes
    expect(passwordProblem('x'.repeat(1025))).toContain('at most');
  });
  it('describes sign-in methods', () => {
    expect(describeSignIn(user())).toBe('password · not signed in');
    expect(describeSignIn(user({ sign_in: { password: true, oidc: true, devices: 1 } }))).toBe('password · SSO · 1 device');
    expect(describeSignIn(user({ sign_in: { password: false, oidc: true, devices: 0 } }), 'Pocket ID')).toBe('Pocket ID · not signed in');
    expect(describeSignIn(user({ sign_in: { password: false, oidc: false, devices: 2 } }))).toBe('no sign-in method · 2 devices');
  });
  it('says where admin comes from', () => {
    expect(adminSource(user())).toBe('');
    expect(adminSource(user({ admin: true, admin_flag: true }))).toBe('Admin');
    const ops = { id: 'g', name: 'ops', admin: true };
    expect(adminSource(user({ admin: true, groups: [ops, { id: 'k', name: 'kids', admin: false }] }))).toBe('Admin through ops');
    expect(adminSource(user({ admin: true, admin_flag: true, groups: [ops] }))).toBe('Admin, and through ops');
  });
  it('checks and diffs a profile edit', () => {
    expect(profileProblem('Ann', 'ann@example.com')).toBe('');
    expect(profileProblem('', '')).toBe('');
    expect(profileProblem('x'.repeat(129), '')).toContain('at most 128');
    for (const bad of ['ann', '@example.com', 'ann@', 'a@b@c', 'a b@example.com']) expect(profileProblem('', bad)).toContain('name@example.com');
    const u = user({ display_name: 'Ann', email: 'a@example.com' });
    expect(profileChanges(u, ' Ann ', 'a@example.com')).toEqual({});
    expect(profileChanges(u, 'Ann L', '')).toEqual({ display_name: 'Ann L', email: '' });
  });
  it('keeps the list sorted', () => {
    const list = [user({ id: 'a', username: 'ann' }), user({ id: 'c', username: 'cat' })];
    expect(upsertUser(list, user({ id: 'b', username: 'bob' })).map((u) => u.id)).toEqual(['a', 'b', 'c']);
    expect(upsertUser(list, user({ id: 'a', username: 'ann', disabled: true }))[0]!.disabled).toBe(true);
    expect(enabledAdmins([user({ admin: true }), user({ admin: true, disabled: true }), user()])).toBe(1);
  });
});
