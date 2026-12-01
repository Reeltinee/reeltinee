# Quality: Auto, or a size you pick

Every player's settings (the gear in the player's controls) has a **Quality**
line. It is **Auto** unless you pick a size.

## Auto: how Reeltinee picks a stream

Reeltinee picks the best version this device plays without converting, and
converts only what it can't play.

When a play starts, the app tells the server what this device can decode:
its video and audio codecs, the largest picture, HDR, and whether the
Reeltinee engine can run in this browser. The server compares that with the
film's versions or the channel's stream, and:

- plays the original file or stream as it is wherever the device can;
- repackages it (no picture change) where only the container is the problem;
- converts only the part the device can't play: the sound alone, or the
  picture, for example HDR tone mapped for a screen without HDR.

So Auto never makes the picture smaller than the original unless the device
can't show the original, or a limit applies: your account's or this
device's quality setting (Settings, Playback), the server's own height limit,
or Save data.

## Picking a size

The Quality page lists the sizes below the original's: up to 1080p, 720p or
480p, whichever are smaller than what's playing. A size is a **maximum**: the
server plays a version within it, a smaller copy the library already has played
as it is, and **converts on the server** only when no version fits. A
conversion uses one of the server's conversion slots, and on a live channel a
new size starts a conversion unless someone is already watching that size. Use
it for a slow connection or a small screen. It applies at once, from where you
are, on a catch-up program too.

Your pick is kept on this device for the next plays, as the device's quality
setting (Settings, Playback, On this device). Pick Auto to go back.

## Save data

Save data, under Quality, holds plays to 720p and about 4 Mbps:

- **Off:** the quality you chose.
- **Auto** (the default): on when the browser says it is on mobile data or has
  asked to save data. Browsers that don't say (Safari, Firefox) count as off.
- **On:** always.

It applies the next time a video starts or changes, and a play it holds shows
a "Save data" label under the title.
