// A picture-based subtitle's cue (PGS, DVD, DVB) over the Reeltinee engine's
// picture. The cue's canvas covers the video's picture, which the engine fits
// into the player at its display aspect (object-fit: contain, webgpu/host/
// surface.css). So the outer SVG fits a box of that aspect the same way, and
// the inner one stretches the canvas over it (a DVD's 720x480 canvas covers a
// 16:9 picture), with the cue's image where the server cropped it from.

import type { PictureCue } from '../lib/vtt';

export function PictureSubtitle({ cue, class: cls }: { cue: PictureCue; class?: string }) {
  const h = cue.canvas_height;
  const w = h * cue.aspect;
  return (
    <svg
      class={cls}
      viewBox={`0 0 ${w} ${h}`}
      preserveAspectRatio="xMidYMid meet"
      aria-hidden="true"
      data-testid="new-player-picture-subtitle"
    >
      <svg width={w} height={h} viewBox={`0 0 ${cue.canvas_width} ${cue.canvas_height}`} preserveAspectRatio="none">
        <image href={cue.src} x={cue.x} y={cue.y} width={cue.width} height={cue.height} preserveAspectRatio="none" />
      </svg>
    </svg>
  );
}
