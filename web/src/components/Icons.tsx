// The app's line icons, drawn in currentColor so a link's color (and its
// active state) colors its icon.

import type { ComponentChildren } from 'preact';

function Line({ children, class: cls = 'w-6 h-6', width = 2 }: { children: ComponentChildren; class?: string; width?: number }) {
  return (
    <svg
      class={cls}
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth={width}
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
    >
      {children}
    </svg>
  );
}

export function HomeIcon({ class: cls }: { class?: string }) {
  return (
    <Line class={cls}>
      <path d="M4 10.5L12 4l8 6.5V19a1 1 0 0 1-1 1h-4.5v-5.5h-5V20H5a1 1 0 0 1-1-1z" />
    </Line>
  );
}

export function WatchIcon({ class: cls }: { class?: string }) {
  return (
    <Line class={cls}>
      <rect x="3" y="5" width="18" height="14" rx="2" />
      <path d="M10 9l5 3-5 3z" fill="currentColor" />
    </Line>
  );
}

/** Movies: a film frame with sprocket holes. */
export function MoviesIcon({ class: cls }: { class?: string }) {
  return (
    <Line class={cls}>
      <rect x="4" y="3" width="16" height="18" rx="2" />
      <path d="M8 3v18M16 3v18M4 8h4M4 12h4M4 16h4M16 8h4M16 12h4M16 16h4" />
    </Line>
  );
}

/** Shows: stacked episodes. */
export function ShowsIcon({ class: cls }: { class?: string }) {
  return (
    <Line class={cls}>
      <rect x="3" y="8" width="18" height="12" rx="2" />
      <path d="M6 5h12M8.5 2.5h7" />
    </Line>
  );
}

export function LiveTVIcon({ class: cls }: { class?: string }) {
  return (
    <Line class={cls}>
      <rect x="3" y="6" width="18" height="13" rx="2" />
      <path d="M8 3l4 3 4-3" />
    </Line>
  );
}

export function SearchIcon({ class: cls }: { class?: string }) {
  return (
    <Line class={cls}>
      <circle cx="11" cy="11" r="7" />
      <path d="M20 20l-4-4" />
    </Line>
  );
}

export function SettingsIcon({ class: cls }: { class?: string }) {
  return (
    <Line class={cls}>
      <circle cx="12" cy="12" r="3" />
      <path d="M19 12a7 7 0 0 0-.1-1.2l2-1.6-2-3.4-2.4 1a7 7 0 0 0-2-1.2L14 3h-4l-.5 2.6a7 7 0 0 0-2 1.2l-2.4-1-2 3.4 2 1.6A7 7 0 0 0 5 12c0 .4 0 .8.1 1.2l-2 1.6 2 3.4 2.4-1a7 7 0 0 0 2 1.2L10 21h4l.5-2.6a7 7 0 0 0 2-1.2l2.4 1 2-3.4-2-1.6c.1-.4.1-.8.1-1.2z" />
    </Line>
  );
}

export function BackIcon({ class: cls = 'w-5 h-5' }: { class?: string }) {
  return (
    <Line class={cls} width={2.2}>
      <path d="M15 5l-7 7 7 7" />
    </Line>
  );
}

export function PlayIcon({ class: cls = 'w-4 h-4' }: { class?: string }) {
  return (
    <svg class={cls} viewBox="0 0 24 24" aria-hidden="true">
      <path d="M7 4v16l13-8z" fill="currentColor" />
    </svg>
  );
}

export function PlusIcon({ class: cls }: { class?: string }) {
  return (
    <Line class={cls}>
      <path d="M12 5v14M5 12h14" />
    </Line>
  );
}

export function CheckIcon({ class: cls }: { class?: string }) {
  return (
    <Line class={cls}>
      <path d="M5 12l5 5 9-10" />
    </Line>
  );
}

/** An arrow into a tray: keeping a streamed title in the library. */
export function KeepIcon({ class: cls }: { class?: string }) {
  return (
    <Line class={cls}>
      <path d="M12 4v11M7 10l5 5 5-5M5 19h14" />
    </Line>
  );
}

/** A clock face: waiting for something. */
export function ClockIcon({ class: cls }: { class?: string }) {
  return (
    <Line class={cls}>
      <circle cx="12" cy="12" r="8" />
      <path d="M12 8v4l3 2" />
    </Line>
  );
}

/** A screen with waves: casting it to another one. */
export function CastIcon({ class: cls }: { class?: string }) {
  return (
    <Line class={cls}>
      <rect x="3" y="5" width="18" height="14" rx="2" />
      <path d="M3 16a5 5 0 0 1 5 5" />
      <path d="M3 12a9 9 0 0 1 9 9" />
    </Line>
  );
}

/** A screen with the triangle pointing up into it. */
export function AirPlayIcon({ class: cls }: { class?: string }) {
  return (
    <Line class={cls}>
      <path d="M4 16H3a1 1 0 0 1-1-1V5a1 1 0 0 1 1-1h18a1 1 0 0 1 1 1v10a1 1 0 0 1-1 1h-1" />
      <path d="M12 14l5 7H7z" fill="currentColor" />
    </Line>
  );
}

export function PauseIcon({ class: cls = 'w-4 h-4' }: { class?: string }) {
  return (
    <svg class={cls} viewBox="0 0 24 24" aria-hidden="true">
      <path d="M6 4h4v16H6zM14 4h4v16h-4z" fill="currentColor" />
    </svg>
  );
}

/** A turning arrow around the seconds it skips: back (anticlockwise) or forward. */
function Skip({ class: cls, forward, seconds }: { class?: string; forward?: boolean; seconds: number }) {
  return (
    <Line class={cls} width={1.8}>
      <g transform={forward ? 'translate(24 0) scale(-1 1)' : undefined}>
        <path d="M4.5 12.5a7.5 7.5 0 1 0 2.6-5.7" />
        <path d="M7.5 2.5L6.6 7l4.5.8" />
      </g>
      {/* The number is never mirrored. */}
      <text
        x="12"
        y="15.4"
        text-anchor="middle"
        font-size={seconds < 10 ? 8 : 7}
        font-weight="700"
        font-family="system-ui, sans-serif"
        fill="currentColor"
        stroke="none"
      >
        {seconds}
      </text>
    </Line>
  );
}

export function SkipBackIcon({ class: cls, seconds }: { class?: string; seconds: number }) {
  return <Skip class={cls} seconds={seconds} />;
}

export function SkipForwardIcon({ class: cls, seconds }: { class?: string; seconds: number }) {
  return <Skip class={cls} seconds={seconds} forward />;
}

/** A speaker: with a cross when muted, else one wave (quiet) or two. */
export function VolumeIcon({ class: cls, level }: { class?: string; level: 'muted' | 'low' | 'high' }) {
  return (
    <Line class={cls}>
      <path d="M4 9.5v5h3.5L12 18.5v-13L7.5 9.5z" fill="currentColor" />
      {level === 'muted' ? (
        <path d="M16 9.5l5 5M21 9.5l-5 5" />
      ) : (
        <>
          <path d="M15.5 9a4 4 0 0 1 0 6" />
          {level === 'high' && <path d="M18 6.5a7.5 7.5 0 0 1 0 11" />}
        </>
      )}
    </Line>
  );
}

/** Captions: the audio and subtitle picker. */
export function CaptionsIcon({ class: cls }: { class?: string }) {
  return (
    <Line class={cls}>
      <rect x="3" y="5" width="18" height="14" rx="2" />
      <path d="M10.5 10.5a2 2 0 1 0 0 3M17 10.5a2 2 0 1 0 0 3" />
    </Line>
  );
}

/** A screen with a smaller one in its corner. */
export function PipIcon({ class: cls }: { class?: string }) {
  return (
    <Line class={cls}>
      <path d="M21 10V7a2 2 0 0 0-2-2H5a2 2 0 0 0-2 2v10a2 2 0 0 0 2 2h4" />
      <rect x="12.5" y="13" width="8.5" height="6" rx="1" fill="currentColor" />
    </Line>
  );
}

/** Four corners pointing out; with exit, pointing in. */
export function FullscreenIcon({ class: cls, exit }: { class?: string; exit?: boolean }) {
  return (
    <Line class={cls}>
      {exit ? (
        <path d="M9 4v5H4M15 4v5h5M9 20v-5H4M15 20v-5h5" />
      ) : (
        <path d="M4 9V4h5M20 9V4h-5M4 15v5h5M20 15v5h-5" />
      )}
    </Line>
  );
}

export function CloseIcon({ class: cls }: { class?: string }) {
  return (
    <Line class={cls} width={2.2}>
      <path d="M6 6l12 12M18 6L6 18" />
    </Line>
  );
}

/** Channel up or down: a chevron. */
export function ChevronIcon({ class: cls, up }: { class?: string; up?: boolean }) {
  return (
    <Line class={cls} width={2.2}>
      <path d={up ? 'M5 15l7-7 7 7' : 'M5 9l7 7 7-7'} />
    </Line>
  );
}

const EYE_OFF =
  'M13.875 18.825A10.05 10.05 0 0112 19c-4.478 0-8.268-2.943-9.543-7a9.97 9.97 0 011.563-3.029m5.858.908a3 3 0 114.243 4.243M9.878 9.878l4.242 4.242M9.88 9.88l-3.29-3.29m7.532 7.532l3.29 3.29M3 3l3.59 3.59m0 0A9.953 9.953 0 0112 5c4.478 0 8.268 2.943 9.543 7a10.025 10.025 0 01-4.132 5.411m0 0L21 21';

/** The password-visibility eye from settings.html. */
export function EyeIcon({ open }: { open: boolean }) {
  return open ? (
    <svg class="w-5 h-5" fill="none" stroke="currentColor" viewBox="0 0 24 24" aria-hidden="true">
      <path strokeLinecap="round" strokeLinejoin="round" strokeWidth="2" d="M15 12a3 3 0 11-6 0 3 3 0 016 0z" />
      <path
        strokeLinecap="round"
        strokeLinejoin="round"
        strokeWidth="2"
        d="M2.458 12C3.732 7.943 7.523 5 12 5c4.478 0 8.268 2.943 9.542 7-1.274 4.057-5.064 7-9.542 7-4.477 0-8.268-2.943-9.542-7z"
      />
    </svg>
  ) : (
    <svg class="w-5 h-5" fill="none" stroke="currentColor" viewBox="0 0 24 24" aria-hidden="true">
      <path strokeLinecap="round" strokeLinejoin="round" strokeWidth="2" d={EYE_OFF} />
    </svg>
  );
}

/** A star: filled for a favorite. */
export function StarIcon({ class: cls = 'w-5 h-5', on }: { class?: string; on?: boolean }) {
  return (
    <Line class={cls} width={1.8}>
      <path
        d="M12 3.6l2.6 5.3 5.8.8-4.2 4.1 1 5.8-5.2-2.7-5.2 2.7 1-5.8-4.2-4.1 5.8-.8z"
        fill={on ? 'currentColor' : 'none'}
      />
    </Line>
  );
}

/** A padlock: picking this profile asks for its PIN. */
export function LockIcon({ class: cls }: { class?: string }) {
  return (
    <Line class={cls}>
      <rect x="5" y="11" width="14" height="10" rx="2" />
      <path d="M8 11V8a4 4 0 0 1 8 0v3" />
    </Line>
  );
}

/** A pencil: changing a profile. */
export function PencilIcon({ class: cls }: { class?: string }) {
  return (
    <Line class={cls}>
      <path d="M4 20h4L19 9l-4-4L4 16v4zM14 6l4 4" />
    </Line>
  );
}

export function SavedIcon({ class: cls }: { class?: string }) {
  return <Line class={cls}><path d="M5 4a1 1 0 0 1 1-1h12a1 1 0 0 1 1 1v17l-7-5-7 5Z" /></Line>;
}

export function ControlsIcon() {
  return <Line>
    <path d="M3 7h4m4 0h10M3 17h10m4 0h4" />
    <circle cx="9" cy="7" r="2.5" /><circle cx="15" cy="17" r="2.5" />
  </Line>;
}

export function GuideIcon() {
  return <Line><path d="M3 5h18M3 12h18M3 19h18M9 5v7m6 0v7" /></Line>;
}

export function StopIcon() {
  return <Line><rect x="5" y="5" width="14" height="14" rx="2" fill="currentColor" /></Line>;
}

export function ShrinkIcon() {
  return <Line><path d="M4 4h16v8M4 4v16h6M8 8l5 5m0-5v5H8" /><rect x="14" y="15" width="7" height="5" rx="1" /></Line>;
}
