# Brand (Reeltinee)

The web app's look comes from the brand that reeltinee-ios keeps in `Branding/`
(`Branding/COLOR-TILES.md` and `Branding/UI-MOTIF.md`). This directory holds the web's copy.

| File | What it is |
|---|---|
| `reeltinee.json` | The design tokens, a byte-for-byte copy of reeltinee-ios `Branding/tokens/reeltinee.json`. Never edit it here. |
| `tokens.css` | CSS variables (`--rt-*`) generated from it by `node scripts/brand-tokens.mjs`. `index.css` maps Tailwind's color names onto them. |
| `theme.ts` | The name people see (`APP_NAME`), the tagline, and the three palettes (Color Tiles by default, Mid-Century Modern and Sunset Matinee), chosen per device in Settings, Appearance. |

The artwork in `public/brand/` (the wordmarks, the drive-in scenery) and the
icons in `public/icons/` come from the same `Branding/` directory, unchanged
apart from resizing the icons: the wordmarks from `Branding/assets/logos/`
(`*-small.svg` for the bars, the full one for sign-in), the icons from
`Branding/assets/icons/ios-mid-century.png` (16 and 32 px from
`ios-mid-century-small.png`). `src/brand/launchArt.ts`'s `R_BULBS` is the full
set in `Shared/MarqueeGeometry.generated.swift`.

The live channel Retry screen uses `public/brand/cat-retry.webp`, a
lossless WebP of the supplied 2100 by 1260 cat artwork. The paw sits
90% across and 69% down the image. At large text sizes or when space
is tight, the screen keeps the message and actions and hides the cat.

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

Bricolage Grotesque is a variable font served from
`public/brand/bricolage.woff2`. Settings → Appearance links to
[`BricolageGrotesque-OFL.txt`](../../public/licenses/BricolageGrotesque-OFL.txt).
Text uses the normal width. Display names use weight 760, 88% width and
−0.015 em tracking. The system supplies glyphs outside the font's coverage.
Lobster Two appears only in the wordmark artwork.

## Layout and motion

`src/tiles.css` uses the same layout across palettes. At 768 CSS pixels and
above, Home uses two rows. Smaller windows stack Live TV over paired tiles
and a dock. The active palette supplies the tile fields and ink. Titles
sample their poster locally and use a dark field with at least 7:1 contrast
against the foreground. A missing image falls back to ink.

`src/lib/motion.ts` drives the focus line and rectangle transitions.
`src/lib/passage.ts` remembers the opening link and scroll position in
history. A missing destination skips the shared picture movement. Reduced
motion uses a short fade and places focus immediately. The system's
increased contrast setting strengthens edges and text in all palettes.
