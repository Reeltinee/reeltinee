package api

import (
	"strings"
	"testing"
)

// Every URI FFmpeg's HLS demuxer would open goes through rewrite: unquoted
// attribute values, quoted ones with escapes, and lines that end at a bare
// \r or a NUL (FFmpeg's line ends) all count.
func TestRewriteURIsReadsAsFFmpeg(t *testing.T) {
	mark := func(u string) string { return "RELAY(" + u + ")" }
	for _, tc := range []struct{ name, in, want string }{
		{"quoted key", "#EXT-X-KEY:METHOD=AES-128,URI=\"k.bin\",IV=0x1",
			"#EXT-X-KEY:METHOD=AES-128,URI=\"RELAY(k.bin)\",IV=0x1\n"},
		{"unquoted key", "#EXT-X-KEY:METHOD=AES-128,URI=http://169.254.169.254/latest,IV=0x1",
			"#EXT-X-KEY:METHOD=AES-128,URI=\"RELAY(http://169.254.169.254/latest)\",IV=0x1\n"},
		{"unquoted map", "#EXT-X-MAP:URI=http://127.0.0.1:8080/init.mp4",
			"#EXT-X-MAP:URI=\"RELAY(http://127.0.0.1:8080/init.mp4)\"\n"},
		{"escaped quote", `#EXT-X-MAP:URI="a\"b",BYTERANGE="1@0"`,
			"#EXT-X-MAP:URI=\"RELAY(a\"b)\",BYTERANGE=\"1@0\"\n"},
		{"uri in another value", `#EXT-X-MEDIA:NAME="x URI=y",URI=http://10.0.0.1/a.m3u8`,
			"#EXT-X-MEDIA:NAME=\"x URI=y\",URI=\"RELAY(http://10.0.0.1/a.m3u8)\"\n"},
		{"bare CR", "#EXTINF:4,\rhttp://169.254.169.254/x.ts",
			"#EXTINF:4,\nRELAY(http://169.254.169.254/x.ts)\n"},
		{"NUL", "#EXTINF:4,\x00http://127.0.0.1/x.ts",
			"#EXTINF:4,\nRELAY(http://127.0.0.1/x.ts)\n"},
		{"CRLF", "#EXTM3U\r\n#EXTINF:4,\r\nseg.ts\r\n",
			"#EXTM3U\n#EXTINF:4,\nRELAY(seg.ts)\n"},
	} {
		if got := rewriteURIs(tc.in, mark); got != tc.want {
			t.Errorf("%s:\n got %q\nwant %q", tc.name, got, tc.want)
		}
	}
}

// No URI survives unrewritten in what rewriteURIs returns, however the
// attributes are written: every remaining URI= value is a relay URL.
func TestRewriteURIsLeavesNoForeignURI(t *testing.T) {
	in := strings.Join([]string{
		"#EXTM3U",
		"#EXT-X-KEY:METHOD=AES-128,URI=http://a/,URI=\"http://b/\"",
		"#EXT-X-KEY:METHOD=AES-128, URI=http://c/ ,IV=1",
		"#EXT-X-MAP:URI=\"http://d/\\\\\",URI=http://e/",
	}, "\n")
	out := rewriteURIs(in, func(string) string { return "R" })
	for _, foreign := range []string{"http://a/", "http://b/", "http://c/", "http://e/"} {
		if strings.Contains(out, foreign) {
			t.Errorf("%s left in %q", foreign, out)
		}
	}
}
