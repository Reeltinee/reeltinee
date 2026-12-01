#!/usr/bin/env python3
"""MPEG-TS, H.264 and ADTS helpers for make.sh.

  nal.py ps-before-aud IN.ts OUT.ts  move each H.264 access unit's SPS and PPS ahead of its AUD
  nal.py adts-main IN.aac OUT.aac    rewrite every ADTS header's profile bits to AAC Main
  nal.py types FILE.ts               print each H.264 access unit's NAL unit types, one per line
  nal.py a53cc IN.h264 OUT.h264      give each access unit of an Annex B H.264 stream without B-frames
                                     an A/53 SEI carrying CEA-608 CC1 (cc_script's captions)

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


def odd_parity(b):
    return b | (0 if bin(b).count('1') % 2 else 0x80)


def cc_script():
    """CEA-608 CC1 byte pairs, one per frame: two pop-on captions, then two roll-up rows, then an erase.

    Control codes are sent twice, as encoders do. The text each one shows, as FFmpeg's decoder and the
    engine's read it, is in README.md."""
    ctl = lambda lo: [(0x14, lo), (0x14, lo)]  # noqa: E731
    pac = lambda hi, lo: [(hi, lo), (hi, lo)]  # noqa: E731

    def text(s):
        s += ' ' * (len(s) % 2)
        return [(ord(s[i]), ord(s[i + 1])) for i in range(0, len(s), 2)]

    RCL, EDM, CR, EOC, RU2 = 0x20, 0x2C, 0x2D, 0x2F, 0x25
    script = []

    def at(frame, pairs):
        script.extend([(0x80, 0x80)] * (frame - len(script)))
        script.extend(pairs)

    # Pop-on, row 15: "Hello, captions ♪" (0x11 0x37 is the music note)
    at(0, ctl(RCL) + pac(0x14, 0x70) + text('Hello, captions ') + [(0x11, 0x37), (0x11, 0x37)] + ctl(EOC))
    # Pop-on, rows 14 and 15
    at(30, ctl(RCL) + pac(0x14, 0x50) + text('Two rows') + pac(0x14, 0x70) + text('of pop-on') + ctl(EOC))
    # Roll-up, two rows: the base row (15) rolls up on a carriage return
    at(55, ctl(RU2) + text('Rolling') + ctl(CR) + text('up'))
    at(80, ctl(EDM))
    return [(odd_parity(a), odd_parity(b)) for a, b in script]


def a53_sei(pair):
    """An H.264 SEI NAL unit (with its start code) of one A/53 cc_data: the CC1 pair and an empty field 2."""
    cc = bytes([0xC2, 0xFF, 0xFC, *pair, 0xFD, 0x80, 0x80, 0xFF])  # process_cc_data, cc_count 2; em_data
    payload = bytes([0xB5, 0x00, 0x31]) + b'GA94' + b'\x03' + cc
    rbsp = bytes([4, len(payload)]) + payload + b'\x80'
    out, zeros = bytearray(), 0
    for b in rbsp:  # emulation prevention
        if zeros >= 2 and b <= 3:
            out.append(3)
            zeros = 0
        out.append(b)
        zeros = zeros + 1 if b == 0 else 0
    return b'\x00\x00\x00\x01\x06' + bytes(out)


def a53cc(src, dst):
    cs = chunks(open(src, 'rb').read())
    script = cc_script()
    out, frame = bytearray(), -1
    for c in cs:
        out += c
        if nal_type(c) == AUD:
            frame += 1
            out += a53_sei(script[frame] if frame < len(script) else (0x80, 0x80))
    if frame + 1 < len(script):
        sys.exit(f'{frame + 1} frames, the captions need {len(script)}')
    open(dst, 'wb').write(out)


if __name__ == '__main__':
    cmd, *args = sys.argv[1:]
    {'ps-before-aud': ps_before_aud, 'adts-main': adts_main, 'types': types, 'a53cc': a53cc}[cmd](*args)
