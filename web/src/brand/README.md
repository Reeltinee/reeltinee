# Brand (Reeltinee)

The web app's look comes from the brand that reeltinee-ios keeps in `Branding/`
(the spec is `Branding/UI-MOTIF.md`). This directory holds the web's copy.

| File | What it is |
|---|---|
| `reeltinee.json` | The design tokens, a byte-for-byte copy of reeltinee-ios `Branding/tokens/reeltinee.json`. Never edit it here. |
| `tokens.css` | CSS variables (`--rt-*`) generated from it by `node scripts/brand-tokens.mjs`. `index.css` maps Tailwind's color names onto them. |
| `theme.ts` | The name people see (`APP_NAME`), the tagline, and the two themes (Mid-Century Modern by default, Sunset Matinee), chosen per device in Settings, Appearance. |

The artwork in `public/brand/` (the wordmarks, the drive-in scenery) and the
icons in `public/icons/` come from the same `Branding/` directory, unchanged
apart from resizing the icons: the wordmarks from `Branding/assets/logos/`
(`*-small.svg` for the bars, the full one for sign-in), the icons from
`Branding/assets/icons/ios-mid-century.png` (16 and 32 px from
`ios-mid-century-small.png`). `src/brand/launchArt.ts`'s `R_BULBS` is the full
set in `Shared/MarqueeGeometry.generated.swift`.

## Profile avatars

The preset profile pictures (server/docs/profiles.md, "Avatars") are drawn
here first and shared with the Apple and Android apps: `public/avatars/<id>.svg`
(96 by 96, transparent, drawn on the profile's color inside a circle) and
`avatars.json` (the preset ids, the color values and the initials' text
color, each at least 3:1 against the initials). The apps copy both; a new
preset or color is additive (an app that doesn't know one draws initials on
gray).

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
licenses are `public/licenses/`, linked from Settings, Appearance. Lobster
Two appears only inside the wordmark artwork, never as live text.
