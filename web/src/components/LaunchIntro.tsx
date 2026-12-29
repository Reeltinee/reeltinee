// The launch intro, "Showtime" (reeltinee-ios Branding/LAUNCH.md): a drive-in
// at dusk comes up out of the page's color, the bulbs light one after
// another round the marquee R, "eeltinee" writes itself in, the swoosh
// draws and the starburst twinkles; then the drive-in screen glows on and
// opens to fill the display with the app. It covers the app only while the
// app loads (lib/intro.ts): it opens as soon as the logo is lit and the page
// is ready, holds a calm loop if the page is slow, and gives way after
// INTRO_MAX_MS whatever happens. A click or a key skips it (a short fade);
// with reduced motion it's the still, lit scene, which crossfades away.
//
// One inline SVG drawn to the window's size, so the sky stretches, the
// trees and cars keep to the bottom edge and the logo stays in the safe
// area above the screen; the motion is CSS (index.css, .showtime).

import { useEffect, useState } from 'preact/hooks';
import { LOCKUP_H, LOCKUP_W, R_BULBS, R_PATH, SCRIPT_PATHS, SCRIPT_TRANSFORM, STARBURST_POINTS, SWOOSH_PATH } from '../brand/launchArt';
import { APP_NAME, storedTheme, type Theme } from '../brand/theme';
import { INTRO_MAX_MS, INTRO_MIN_MS, whenIntroReady } from '../lib/intro';

type Phase = 'on' | 'open' | 'skip';

/** How long the screen takes to open into the app, the skip's fade, and reduced motion's crossfade. */
export const OPEN_MS = 550;
const SKIP_MS = 250;
const STILL_MS = 200;

const reducedMotion = () => window.matchMedia?.('(prefers-reduced-motion: reduce)').matches ?? false;

/** The scene's colors per theme (LAUNCH.md, Scene). */
const SCENES: Record<Theme, { sky: [string, string, string]; band: string; trees: string; ground: string; face: string; cream: string; swoosh: string }> = {
  colorTiles: { sky: ['#17140F', '#294A85', '#5B2C4C'], band: '#C03A2A', trees: '#2B2720', ground: '#17140F', face: '#D94A3A', cream: '#F8ECDD', swoosh: '#D94A3A' },
  midCenturyModern: { sky: ['#102B2D', '#0E5A5A', '#0E7C7B'], band: '#E9774A', trees: '#15484A', ground: '#0B2022', face: '#D94A3A', cream: '#F7E9DB', swoosh: '#D94A3A' },
  sunsetMatinee: { sky: ['#201521', '#3B1E47', '#5A2A6C'], band: '#C54E30', trees: '#36243D', ground: '#170F18', face: '#C54E30', cream: '#F6E8D6', swoosh: '#C54E30' },
};
const GOLD = '#F6B347';
/** The launch color: the first frame is exactly it, whatever the theme. */
const INK = 'var(--rt-background)';

const STARS: [number, number][] = [
  [0.08, 0.12], [0.22, 0.32], [0.36, 0.08], [0.5, 0.22], [0.64, 0.06], [0.78, 0.3], [0.9, 0.14], [0.15, 0.55], [0.86, 0.52],
];

export interface Layout {
  w: number;
  h: number;
  horizon: number;
  ground: number;
  unit: number;
  screen: { x: number; y: number; w: number; h: number };
  logo: { x: number; y: number; w: number; h: number };
  /** How far the screen grows, from its center, to cover the display. */
  open: number;
}

/** Where everything goes on a w x h display: portrait puts the logo high and the screen smaller; landscape runs wide. */
export function showtimeLayout(w: number, h: number): Layout {
  const portrait = h > w;
  const unit = Math.min(w, h) / 400;
  const horizon = h * (portrait ? 0.8 : 0.78);
  const ground = h * 0.035;
  const sw = portrait ? w * 0.58 : Math.min(w * 0.34, h * 0.75);
  const sh = (sw * 9) / 16;
  const screen = { x: (w - sw) / 2, y: horizon - sh - h * (portrait ? 0.1 : 0.12), w: sw, h: sh };
  const lw = portrait ? Math.min(w * 0.8, 440) : Math.min(w * 0.4, h * 1.1, 820);
  const lh = (lw * LOCKUP_H) / LOCKUP_W;
  const ly = Math.max((screen.y - lh) * (portrait ? 0.4 : 0.45), h * 0.04);
  const logo = { x: (w - lw) / 2, y: ly, w: lw, h: lh };
  const cx = screen.x + sw / 2;
  const cy = screen.y + sh / 2;
  const open = Math.max(Math.max(cx, w - cx) / (sw / 2), Math.max(cy, h - cy) / (sh / 2)) * 1.05;
  return { w, h, horizon, ground, unit, screen, logo, open };
}

function treeLine(l: Layout): string {
  const step = Math.max(l.unit * 34, 24);
  let d = `M0 ${l.horizon + l.unit * 8}`;
  for (let x = 0, i = 0; x < l.w + step; x += step, i++) {
    d += ` Q${x + step / 4} ${l.horizon - l.unit * (i % 2 === 0 ? 14 : 9)} ${x + step / 2} ${l.horizon + l.unit * 6}`;
    d += ` Q${x + step * 0.75} ${l.horizon - l.unit * 6} ${x + step} ${l.horizon + l.unit * 8}`;
  }
  return d + ` L${l.w + step} ${l.h} L0 ${l.h} Z`;
}

function carRoofs(l: Layout): string[] {
  const s = l.unit * 1.4;
  const g = l.h - l.ground;
  const n = Math.max(Math.floor(l.w / (s * 120)), 3);
  return Array.from({ length: n }, (_, k) => {
    const cx = ((k + 0.5) * l.w) / n;
    return (
      `M${cx - 40 * s} ${g} Q${cx - 36 * s} ${g - 14 * s} ${cx - 22 * s} ${g - 16 * s} L${cx - 12 * s} ${g - 26 * s} ` +
      `L${cx + 14 * s} ${g - 26 * s} L${cx + 26 * s} ${g - 16 * s} Q${cx + 40 * s} ${g - 14 * s} ${cx + 40 * s} ${g} Z`
    );
  });
}

function useWindowSize(): [number, number] {
  const [size, setSize] = useState<[number, number]>(() => [window.innerWidth || 1280, window.innerHeight || 720]);
  useEffect(() => {
    const f = () => setSize([window.innerWidth || 1280, window.innerHeight || 720]);
    window.addEventListener('resize', f);
    return () => window.removeEventListener('resize', f);
  }, []);
  return size;
}

export function LaunchIntro({ onDone }: { onDone: () => void }) {
  const [phase, setPhase] = useState<Phase>('on');
  const [still] = useState(reducedMotion);
  const [theme] = useState(storedTheme);
  const [w, h] = useWindowSize();

  useEffect(() => {
    let minDone = false;
    let isReady = false;
    const open = () => setPhase((p) => (p === 'on' ? 'open' : p));
    const check = () => {
      if (minDone && isReady) open();
    };
    const min = setTimeout(() => {
      minDone = true;
      check();
    }, INTRO_MIN_MS);
    const max = setTimeout(open, INTRO_MAX_MS);
    const stop = whenIntroReady(() => {
      isReady = true;
      check();
    });
    const skip = () => setPhase((p) => (p === 'on' ? 'skip' : p));
    window.addEventListener('keydown', skip, true);
    return () => {
      clearTimeout(min);
      clearTimeout(max);
      stop();
      window.removeEventListener('keydown', skip, true);
    };
  }, []);

  useEffect(() => {
    if (phase === 'on') return;
    const t = setTimeout(onDone, still ? STILL_MS : phase === 'skip' ? SKIP_MS : OPEN_MS);
    return () => clearTimeout(t);
  }, [phase]);

  const l = showtimeLayout(w, h);
  const c = SCENES[theme];
  const s = l.screen;
  const scale = l.logo.w / LOCKUP_W;
  const star = LOCKUP_H / 3;

  return (
    <div
      class={`showtime showtime-${phase}${still ? ' showtime-still' : ''}`}
      role="img"
      aria-label={APP_NAME}
      data-testid="launch-intro"
      onClick={() => setPhase((p) => (p === 'on' ? 'skip' : p))}
    >
      <svg width="100%" height="100%" viewBox={`0 0 ${w} ${h}`} preserveAspectRatio="none" aria-hidden="true" style={{ '--st-open': l.open }}>
        <defs>
          <linearGradient id="st-sky" gradientUnits="userSpaceOnUse" x1="0" y1="0" x2="0" y2={l.horizon}>
            <stop offset="0" stop-color={c.sky[0]} />
            <stop offset="0.5" stop-color={c.sky[1]} />
            <stop offset="1" stop-color={c.sky[2]} />
          </linearGradient>
          <linearGradient id="st-band" gradientUnits="userSpaceOnUse" x1="0" y1={l.horizon - h * 0.2} x2="0" y2={l.horizon + h * 0.04}>
            <stop offset="0" stop-color={c.band} stop-opacity="0" />
            <stop offset="0.7" stop-color={c.band} stop-opacity="0.85" />
            <stop offset="1" stop-color={GOLD} />
          </linearGradient>
          <filter id="st-blur" x="-50%" y="-50%" width="200%" height="200%">
            <feGaussianBlur stdDeviation={Math.max(s.w * 0.04, 4)} />
          </filter>
          <filter id="st-glow" x="-30%" y="-30%" width="160%" height="160%">
            <feGaussianBlur stdDeviation="9" />
          </filter>
          {/* The app shows through the screen, which then grows to fill the display. */}
          <mask id="st-hole" maskUnits="userSpaceOnUse" x="0" y="0" width={w} height={h}>
            <rect width={w} height={h} fill="white" />
            <rect class="st-hole" x={s.x} y={s.y} width={s.w} height={s.h} rx={s.w * 0.02} fill="black" />
          </mask>
          <clipPath id="st-script-clip">
            <rect class="st-reveal st-reveal-script" width={LOCKUP_W} height={LOCKUP_H} />
          </clipPath>
          <clipPath id="st-swoosh-clip">
            <rect class="st-reveal st-reveal-swoosh" width={LOCKUP_W} height={LOCKUP_H} />
          </clipPath>
        </defs>
        <rect width={w} height={h} fill={INK} mask="url(#st-hole)" />
        <g class="st-scene" mask="url(#st-hole)">
          <rect width={w} height={h} fill="url(#st-sky)" />
          <rect y={l.horizon} width={w} height={h - l.horizon} fill={c.sky[2]} />
          <rect y={l.horizon - h * 0.2} width={w} height={h * 0.24} fill="url(#st-band)" />
          {STARS.map(([x, y], i) => (
            <circle key={i} class="st-star" style={{ '--i': i }} cx={x * w} cy={y * l.horizon * 0.7} r={l.unit * (i % 3 === 0 ? 1.6 : 1)} fill={c.cream} />
          ))}
          <rect x={s.x + s.w * 0.475} y={s.y + s.h} width={s.w * 0.05} height={Math.max(l.horizon + l.unit * 10 - s.y - s.h, 0)} fill={c.trees} />
          <path d={treeLine(l)} fill={c.trees} />
          {carRoofs(l).map((d, i) => (
            <path key={i} d={d} fill={c.ground} />
          ))}
          <rect class="st-screen-glow" x={s.x} y={s.y} width={s.w} height={s.h} fill={c.cream} filter="url(#st-blur)" />
          <rect class="st-screen" x={s.x} y={s.y} width={s.w} height={s.h} rx={s.w * 0.02} fill={c.cream} />
          <g transform={`translate(${l.logo.x} ${l.logo.y}) scale(${scale})`}>
            <g transform="translate(5 5)">
              <path class="st-r-glow" d={R_PATH} fill={GOLD} stroke={GOLD} stroke-width="7" stroke-linejoin="round" filter="url(#st-glow)" />
              <path d={R_PATH} fill={c.face} fill-rule="evenodd" stroke={c.cream} stroke-width="7" stroke-linejoin="round" />
              {R_BULBS.map(([x, y], i) => (
                <circle key={i} class="st-bulb" style={{ '--i': i, '--k': i % 3 }} cx={x} cy={y} r="6.5" fill={c.cream} />
              ))}
            </g>
            <g clip-path="url(#st-script-clip)">
              <g class="st-script" fill={c.cream} transform={SCRIPT_TRANSFORM}>
                {SCRIPT_PATHS.map((p, i) => (
                  <path key={i} transform={p.t} d={p.d} />
                ))}
              </g>
            </g>
            <path class="st-swoosh" d={SWOOSH_PATH} fill={c.swoosh} clip-path="url(#st-swoosh-clip)" />
            <g transform={`translate(${LOCKUP_W * 0.97 - star / 2} ${LOCKUP_H * 0.08 - star / 2}) scale(${star / 120})`}>
              <polygon class="st-starburst" points={STARBURST_POINTS} fill={GOLD} />
            </g>
          </g>
        </g>
      </svg>
    </div>
  );
}
