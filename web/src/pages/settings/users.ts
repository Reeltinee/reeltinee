// The Users page's logic, kept apart from the markup for tests.

import type { AdminUser } from '../../api/types';

/** The server's username rule: 1 to 64 of a-z, 0-9, '.', '_', '-' (any case). */
export const USERNAME_RE = /^[a-z0-9._-]{1,64}$/i;
/** The server's password rule, in bytes. */
export const MIN_PASSWORD = 8;
export const MAX_PASSWORD = 1024;

/** What is wrong with a new username, or '' if nothing. */
export function usernameProblem(name: string): string {
  if (!name) return 'Enter a username.';
  if (!USERNAME_RE.test(name)) return "Usernames are 1 to 64 of a-z, 0-9, '.', '_' and '-'.";
  return '';
}

/** What is wrong with a password, or '' if nothing. */
export function passwordProblem(pw: string): string {
  const n = new TextEncoder().encode(pw).length;
  if (n < MIN_PASSWORD) return `Passwords need at least ${MIN_PASSWORD} characters.`;
  if (n > MAX_PASSWORD) return `Passwords are at most ${MAX_PASSWORD} characters.`;
  return '';
}

/** The server's profile limits: display name 128 characters, email 254 bytes. */
export const MAX_DISPLAY_NAME = 128;
export const MAX_EMAIL = 254;

/** What is wrong with a display name or email (as the server checks them), or '' if nothing. */
export function profileProblem(displayName: string, email: string): string {
  if ([...displayName.trim()].length > MAX_DISPLAY_NAME) return `Display names are at most ${MAX_DISPLAY_NAME} characters.`;
  const e = email.trim();
  if (e === '') return '';
  const at = e.indexOf('@');
  if (at <= 0 || at === e.length - 1 || e.indexOf('@', at + 1) >= 0 || /\s/.test(e) || new TextEncoder().encode(e).length > MAX_EMAIL) {
    return 'Enter an email like name@example.com, or leave it empty.';
  }
  return '';
}

/** The PATCH body for a profile edit: only what differs from the user. */
export function profileChanges(u: AdminUser, displayName: string, email: string): Record<string, string> {
  const out: Record<string, string> = {};
  if (displayName.trim() !== u.display_name) out.display_name = displayName.trim();
  if (email.trim() !== u.email) out.email = email.trim();
  return out;
}

/** How a user signs in, as "password · SSO · 2 devices"; provider is what the OIDC provider is called. */
export function describeSignIn(u: AdminUser, provider = 'SSO'): string {
  const parts: string[] = [];
  if (u.sign_in.password) parts.push('password');
  if (u.sign_in.oidc) parts.push(provider);
  if (parts.length === 0) parts.push('no sign-in method');
  const d = u.sign_in.devices;
  parts.push(d === 0 ? 'not signed in' : `${d} device${d === 1 ? '' : 's'}`);
  return parts.join(' · ');
}

/** Where an admin's role comes from, for the badge's title. */
export function adminSource(u: AdminUser): string {
  if (!u.admin) return '';
  const groups = u.groups.filter((g) => g.admin).map((g) => g.name);
  if (u.admin_flag && groups.length) return `Admin, and through ${groups.join(', ')}`;
  if (u.admin_flag) return 'Admin';
  return `Admin through ${groups.join(', ')}`;
}

/** Replaces a user in the list (or adds one), keeping it sorted by username. */
export function upsertUser(list: AdminUser[], u: AdminUser): AdminUser[] {
  return [...list.filter((x) => x.id !== u.id), u].sort((a, b) => a.username.localeCompare(b.username));
}

/** The enabled admins in the list. */
export function enabledAdmins(list: AdminUser[]): number {
  return list.filter((u) => u.admin && !u.disabled).length;
}
