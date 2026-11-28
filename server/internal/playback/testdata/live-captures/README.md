# Live captures

Two synthetic MPEG-TS clips, about a quarter second each, that reproduce bitstream quirks some live
channels' raw ingest has. Their pictures are FFmpeg's test patterns and their sound
sine tones. `make.sh` regenerates both (ffmpeg with libx264, and Python 3); `nal.py` is its helper,
and `python3 nal.py types <file>` prints each access unit's NAL unit types. Each clip starts at an
IDR.

- `h264-ps-before-aud.ts`: H.264 High 4.0 720p59.94 whose access units run SPS, PPS, AUD, SEI, IDR
  (the parameter sets ahead of the delimiter), and AAC-LC 48 kHz. x264 writes AUD, SPS, PPS, SEI,
  IDR; `nal.py ps-before-aud` moves the parameter sets ahead of the delimiter inside each video PES.
  The engine's Mediabunny dropped those parameter sets (webgpu/mediabunny.patch).
- `aac-main-24k.ts`: H.264 High 4.2 1080p59.94, and AAC at 24 kHz whose ADTS headers say AAC Main
  (object type 1), as live channels' HE-AAC sometimes does. The clip's audio is LC-encoded with
  the headers' profile bits rewritten (`nal.py adts-main`), so ffprobe reports it as Main.
  Browsers' WebCodecs turn such audio down, so the server gives it no raw ingest
  (playback.NewPlayerUnplayable).

`webgpu/build.sh` reads both with the built Mediabunny (webgpu/check-captures.mjs);
`TestRealLiveCaptures` probes them.
