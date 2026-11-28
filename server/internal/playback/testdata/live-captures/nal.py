#!/usr/bin/env python3
"""MPEG-TS, H.264 and ADTS helpers for make.sh.

  nal.py ps-before-aud IN.ts OUT.ts  move each H.264 access unit's SPS and PPS ahead of its AUD
  nal.py adts-main IN.aac OUT.aac    rewrite every ADTS header's profile bits to AAC Main
  nal.py types FILE.ts               print each H.264 access unit's NAL unit types, one per line

ps-before-aud permutes whole start-code-plus-NAL chunks inside each video PES, so every PES keeps
its length and the TS packets keep their layout, timestamps and continuity counters.
"""
import re
import sys

AUD, SPS, PPS = 9, 7, 8


def ts_payloads(data):
    """Yield (pid, payload_unit_start, offset, length) of each TS packet's payload."""
    for p in range(0, len(data) - 187, 188):
        if data[p] != 0x47:
            sys.exit(f'no TS sync at byte {p}')
        pid = ((data[p + 1] & 0x1F) << 8) | data[p + 2]
        afc = (data[p + 3] >> 4) & 3
        off = p + 4
        if afc & 2:
            off += 1 + data[p + 4]
        if afc & 1 and off < p + 188:
            yield pid, bool(data[p + 1] & 0x40), off, p + 188 - off


def video_pes(data):
    """Yield the payload slots of each H.264 PES (the PID whose PES stream_id is 0xE0)."""
    pid_video, pes = None, None
    for pid, start, off, n in ts_payloads(data):
        if start and data[off:off + 4] == b'\x00\x00\x01\xe0':
            pid_video = pid
        if pid != pid_video:
            continue
        if start:
            if pes:
                yield pes
            pes = []
        if pes is not None:
            pes.append((off, n))
    if pes:
        yield pes


def es_of(data, slots):
    """The elementary stream bytes of one PES and the offset where they start."""
    raw = b''.join(data[o:o + n] for o, n in slots)
    return raw, 9 + raw[8]


def chunks(es):
    """Split Annex B bytes into start-code-plus-NAL chunks."""
    starts = [m.start() for m in re.finditer(b'\x00\x00\x01', es)]
    starts = [s - 1 if s and es[s - 1] == 0 else s for s in starts]
    return [es[a:b] for a, b in zip(starts, starts[1:] + [len(es)])]


def nal_type(chunk):
    return chunk[chunk.index(b'\x00\x00\x01') + 3] & 31


def ps_before_aud(src, dst):
    data = bytearray(open(src, 'rb').read())
    for slots in video_pes(data):
        raw, h = es_of(data, slots)
        cs = chunks(raw[h:])
        ps = [c for c in cs if nal_type(c) in (SPS, PPS)]
        new = raw[:h] + b''.join(ps + [c for c in cs if nal_type(c) not in (SPS, PPS)])
        assert len(new) == len(raw)
        i = 0
        for o, n in slots:
            data[o:o + n] = new[i:i + n]
            i += n
    open(dst, 'wb').write(data)


def adts_main(src, dst):
    data = bytearray(open(src, 'rb').read())
    i = frames = 0
    while i + 7 <= len(data):
        if data[i] != 0xFF or data[i + 1] & 0xF6 != 0xF0:
            sys.exit(f'no ADTS sync at byte {i}')
        data[i + 2] &= 0x3F  # profile = audio object type - 1: 0 is AAC Main
        i += ((data[i + 3] & 3) << 11) | (data[i + 4] << 3) | (data[i + 5] >> 5)
        frames += 1
    open(dst, 'wb').write(data)


def types(src):
    data = open(src, 'rb').read()
    for slots in video_pes(data):
        raw, h = es_of(data, slots)
        print(' '.join(str(nal_type(c)) for c in chunks(raw[h:])))


if __name__ == '__main__':
    cmd, *args = sys.argv[1:]
    {'ps-before-aud': ps_before_aud, 'adts-main': adts_main, 'types': types}[cmd](*args)
