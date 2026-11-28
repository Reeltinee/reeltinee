package playback

import (
	"encoding/binary"
	"fmt"
	"math/bits"
	"strings"
)

// initCodecs reads an fMP4 init segment's sample entries and returns its
// tracks' codecs as an HLS CODECS attribute (RFC 6381): "avc1.640028",
// "hvc1.2.4.L153.B0", "mp4a.40.2", "ec-3" and so on, in track order. It
// is read from what FFmpeg wrote, not worked out from the plan, so it
// names the profile and level the encoder chose. ok is false if any
// track's codec has no name here: a partial list would tell a player the
// stream has fewer codecs than it has.
func initCodecs(init []byte) (string, bool) {
	var codecs []string
	ok := true
	for _, trak := range mp4Children(mp4Child(init, "moov"), "trak") {
		stsd := mp4Child(trak, "mdia", "minf", "stbl", "stsd")
		if len(stsd) < 8 {
			ok = false
			continue
		}
		for _, entry := range mp4Boxes(stsd[8:]) { // version, flags, entry count
			c := sampleEntryCodec(entry.typ, entry.body)
			if c == "" {
				ok = false
				continue
			}
			codecs = append(codecs, c)
		}
	}
	if !ok || len(codecs) == 0 {
		return "", false
	}
	return strings.Join(codecs, ","), true
}

// sampleEntryCodec names one sample entry's codec, or "" if it can't.
func sampleEntryCodec(typ string, body []byte) string {
	switch typ {
	case "avc1", "avc3":
		// A VisualSampleEntry's fields take 78 bytes before its boxes.
		c := mp4Find(body, 78, "avcC")
		if len(c) < 4 {
			return ""
		}
		return fmt.Sprintf("%s.%02X%02X%02X", typ, c[1], c[2], c[3])
	case "hvc1", "hev1":
		return hevcCodec(typ, mp4Find(body, 78, "hvcC"))
	case "mp4a":
		return mp4aCodec(audioEntryBoxes(body, "esds"))
	case "ec-3", "ac-3", "alac", "Opus":
		return typ
	case "fLaC":
		return "fLaC"
	}
	return ""
}

// hevcCodec is the ISO/IEC 14496-15 name of an HEVC stream from its
// decoder configuration: profile space and profile, the compatibility
// flags bit-reversed in hex, tier and level, then the constraint bytes
// without trailing zeros.
func hevcCodec(typ string, c []byte) string {
	if len(c) < 13 {
		return ""
	}
	space := []string{"", "A", "B", "C"}[c[1]>>6]
	tier := "L"
	if c[1]&0x20 != 0 {
		tier = "H"
	}
	compat := bits.Reverse32(binary.BigEndian.Uint32(c[2:6]))
	s := fmt.Sprintf("%s.%s%d.%X.%s%d", typ, space, c[1]&0x1f, compat, tier, c[12])
	constraints := c[6:12]
	for len(constraints) > 0 && constraints[len(constraints)-1] == 0 {
		constraints = constraints[:len(constraints)-1]
	}
	for _, b := range constraints {
		s += fmt.Sprintf(".%X", b)
	}
	return s
}

// mp4aCodec names an MPEG-4 audio entry from its esds: mp4a.40.<audio
// object type> for MPEG-4 audio (AAC LC is mp4a.40.2), else mp4a.<object
// type indication> in hex (MP3 is mp4a.6B).
func mp4aCodec(esds []byte) string {
	if len(esds) < 4 {
		return ""
	}
	es, ok := mp4Descriptor(esds[4:], 0x03) // after version and flags
	if !ok || len(es) < 3 {
		return ""
	}
	flags := es[2]
	es = es[3:] // ES_ID, flags
	if flags&0x80 != 0 {
		es = es[min(2, len(es)):] // dependsOn_ES_ID
	}
	if flags&0x40 != 0 && len(es) > 0 {
		es = es[min(1+int(es[0]), len(es)):] // URL
	}
	if flags&0x20 != 0 {
		es = es[min(2, len(es)):] // OCR_ES_ID
	}
	dc, ok := mp4Descriptor(es, 0x04)
	if !ok || len(dc) < 13 {
		return ""
	}
	if dc[0] != 0x40 {
		return fmt.Sprintf("mp4a.%02X", dc[0])
	}
	asc, ok := mp4Descriptor(dc[13:], 0x05)
	if !ok || len(asc) < 1 {
		return ""
	}
	aot := int(asc[0] >> 3)
	if aot == 31 && len(asc) >= 2 {
		aot = 32 + int(asc[0]&0x07)<<3 | int(asc[1]>>5)
	}
	return fmt.Sprintf("mp4a.40.%d", aot)
}

// mp4Descriptor returns the body of the descriptor at the start of b if
// its tag is tag (ISO/IEC 14496-1: a tag, then a size in 7-bit groups).
func mp4Descriptor(b []byte, tag byte) ([]byte, bool) {
	if len(b) < 2 || b[0] != tag {
		return nil, false
	}
	size, i := 0, 1
	for ; i < len(b) && i <= 4; i++ {
		size = size<<7 | int(b[i]&0x7f)
		if b[i]&0x80 == 0 {
			i++
			break
		}
	}
	if i+size > len(b) {
		return nil, false
	}
	return b[i : i+size], true
}

// audioEntryBoxes finds box typ among an AudioSampleEntry's boxes, which
// follow 28 bytes of fields, or 44 or 64 in QuickTime's sound description
// versions 1 and 2.
func audioEntryBoxes(body []byte, typ string) []byte {
	if len(body) < 28 {
		return nil
	}
	skip := 28
	switch binary.BigEndian.Uint16(body[8:10]) {
	case 1:
		skip = 44
	case 2:
		skip = 64
	}
	return mp4Find(body, skip, typ)
}

type mp4Box struct {
	typ  string
	body []byte
}

// mp4Boxes splits b into the boxes it holds, stopping at one that
// doesn't fit.
func mp4Boxes(b []byte) []mp4Box {
	var out []mp4Box
	for len(b) >= 8 {
		size := uint64(binary.BigEndian.Uint32(b))
		hdr := uint64(8)
		switch size {
		case 0:
			size = uint64(len(b))
		case 1:
			if len(b) < 16 {
				return out
			}
			size, hdr = binary.BigEndian.Uint64(b[8:]), 16
		}
		if size < hdr || size > uint64(len(b)) {
			return out
		}
		out = append(out, mp4Box{string(b[4:8]), b[hdr:size]})
		b = b[size:]
	}
	return out
}

// mp4Children is the bodies of b's boxes of type typ.
func mp4Children(b []byte, typ string) [][]byte {
	var out [][]byte
	for _, x := range mp4Boxes(b) {
		if x.typ == typ {
			out = append(out, x.body)
		}
	}
	return out
}

// mp4Child follows path down from b, taking the first box of each type.
func mp4Child(b []byte, path ...string) []byte {
	for _, typ := range path {
		c := mp4Children(b, typ)
		if len(c) == 0 {
			return nil
		}
		b = c[0]
	}
	return b
}

// mp4Find is the body of box typ among those in body after skip bytes.
func mp4Find(body []byte, skip int, typ string) []byte {
	if len(body) < skip {
		return nil
	}
	return mp4Child(body[skip:], typ)
}

// withCodecs adds CODECS to a master playlist's EXT-X-STREAM-INF, if it
// has none.
func withCodecs(master, codecs string) string {
	var b strings.Builder
	for line := range strings.Lines(master) {
		if strings.HasPrefix(line, "#EXT-X-STREAM-INF:") && !strings.Contains(line, "CODECS=") {
			line = strings.TrimRight(line, "\n") + `,CODECS="` + codecs + `"` + "\n"
		}
		b.WriteString(line)
	}
	return b.String()
}
