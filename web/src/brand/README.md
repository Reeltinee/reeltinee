# Brand (Reeltinee)

The web app's look comes from the brand that reeltinee-ios keeps in `Branding/`
(the spec is `Branding/UI-MOTIF.md`). This directory holds the web's copy.

| File | What it is |
|---|---|
| `reeltinee.json` | The design tokens, a byte-for-byte copy of reeltinee-ios `Branding/tokens/reeltinee.json`. Never edit it here. |
| `tokens.css` | CSS variables (`--rt-*`) generated from it by `node scripts/brand-tokens.mjs`. `index.css` maps Tailwind's colour names onto them. |
| `theme.ts` | The name people see (`APP_NAME`), the tagline, and the two themes (Mid-Century Modern by default, Sunset Matinee), chosen per device in Settings, Appearance. |

The artwork in `public/brand/` (the wordmarks, the drive-in scenery) and the
icons in `public/icons/` come from the same `Branding/` directory, unchanged
apart from resizing the icons.

## Keeping the tokens in sync

reeltinee-ios is the source of truth. When its tokens change:

```
git -C ../reeltinee-ios fetch origin
git -C ../reeltinee-ios show origin/main:Branding/tokens/reeltinee.json > src/brand/reeltinee.json
node scripts/brand-tokens.mjs
npm test
```

and say in the pull request which reeltinee-ios commit the copy came from.
`src/brand/tokens.test.ts` fails while `tokens.css` and `reeltinee.json`
disagree, so a copy without the regenerated CSS can't merge.

## Fonts

Barlow Condensed (display) and DM Sans (interface), both SIL OFL 1.1, come
from the `@fontsource/*` packages and are bundled into the build, so the
server serves them itself (`font-src 'self'`); nothing loads from a CDN. Their
licences are `public/licenses/`, linked from Settings, Appearance. Lobster
Two appears only inside the wordmark artwork, never as live text.
