# Live captures

Synthetic MPEG-TS clips: two, about a quarter second each, that reproduce bitstream quirks some live
channels' raw ingest has, and two of closed captions. Their pictures are FFmpeg's test patterns and their sound, where
they have any, sine tones. `make.sh` regenerates them (ffmpeg with libx264, and Python 3); `nal.py` is its helper,
and `python3 nal.py types <file>` prints each access unit's NAL unit types. Each clip starts at an
IDR.

- `h264-ps-before-aud.ts`: H.264 High 4.0 720p59.94 whose access units run SPS, PPS, AUD, SEI, IDR
  (the parameter sets ahead of the delimiter), and AAC-LC 48 kHz. x264 writes AUD, SPS, PPS, SEI,
  IDR; `nal.py ps-before-aud` moves the parameter sets ahead of the delimiter inside each video PES.
  The engine's Mediabunny dropped those parameter sets (webgpu/mediabunny.patch).
- `aac-main-24k.ts`: H.264 High 4.2 1080p59.94, and AAC at 24 kHz whose ADTS headers say AAC Main
  (object type 1), as live channels' HE-AAC sometimes does. The clip's audio is LC-encoded with
  the headers' profile bits rewritten (`nal.py adts-main`), so ffprobe reports it as Main.
  The engine's Mediabunny gives it the codec string `mp4a.40.2` (WebCodecs has none for Main;
  webgpu/mediabunny.patch), and the server gives it raw ingest only where the page says its
  browser decodes HE-AAC (playback.NewPlayerUnplayable, raw_audio).

- `h264-a53-captions.ts` and `mpeg2-a53-captions.ts`: 3 s of 64x64 video at 29.97 fps whose
  pictures carry CEA-608 CC1 captions in ATSC A/53 user data, as US broadcast does: H.264 from
  libx264 with B-frames (so the captions come in decode order) and MPEG-2 from FFmpeg's mpeg2video,
  each writing the captions from the frames FFmpeg decoded out of a stream `nal.py a53cc` gave an A/53
  SEI per picture. The captions (`nal.py cc_script`): a pop-on caption "Hello, captions ♪" from frame
  14, a two-row one "Two rows / of pop-on" from frame 45, two roll-up rows "Rolling / up" typed from
  frame 55, and an erase at frame 80. FFmpeg's own decoder reads them (`ffmpeg -f lavfi -i
  "movie=h264-a53-captions.ts[out0+subcc]" -map 0:s -f webvtt -`); the engine's tests
  (webgpu/engine.patch, `test/demux/captions`) read a copy of each.

- `mp3-in-mov.mov`: half a second of 64x64 H.264 and 44.1 kHz stereo MP3 in QuickTime, whose sample
  entry FFmpeg's mov muxer names `.mp3` (an MP4 says `mp4a` with an MPEG-1 audio esds). Films kept as
  .mov carry it (Tears of Steel on the demo server). The engine's Mediabunny knew only the `mp4a` form,
  gave the track no codec, and the engine fell back ("The selected audio codec configuration is
  unavailable"; webgpu/mediabunny.patch).

`webgpu/build.sh` reads the first two and `mp3-in-mov.mov` with the built Mediabunny (webgpu/check-captures.mjs);
`TestRealLiveCaptures` probes all four.
