// Prints the licence texts of what the web app's build ships: every production
// dependency in package-lock.json and Tailwind CSS, whose base styles go into the CSS.
// server/Dockerfile serves the result at /third-party-licenses.txt and copies it into
// the image's /usr/share/doc/reeltinee.
//
//   node scripts/third-party-licenses.mjs > dist/third-party-licenses.txt   (from web/, after npm ci)
import fs from 'node:fs';
import path from 'node:path';
import process from 'node:process';

const lock = JSON.parse(fs.readFileSync('package-lock.json', 'utf8'));
const bundled = new Set(['node_modules/tailwindcss']);
const out = ['Reeltinee web app: licences of the code and fonts its build ships', '='.repeat(64)];
for (const [where, meta] of Object.entries(lock.packages)) {
  if (!where || (meta.dev && !bundled.has(where))) continue;
  const dir = where;
  const files = fs.existsSync(dir)
    ? fs.readdirSync(dir).filter((f) => /^(licen[cs]e|copying|notice)/i.test(f)).sort()
    : [];
  if (files.length === 0) {
    process.stderr.write(`no licence file in ${where}\n`);
    process.exit(1);
  }
  for (const f of files) {
    out.push('', `## ${where.replace(/^.*node_modules\//, '')} ${meta.version} (${meta.license ?? 'see below'}): ${f}`, '');
    out.push(fs.readFileSync(path.join(dir, f), 'utf8').trimEnd());
  }
}
process.stdout.write(out.join('\n') + '\n');
