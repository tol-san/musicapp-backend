package catalog

import (
	"strings"
	"testing"
)

func TestLyricUploads(t *testing.T) {
	for _, tc := range []struct {
		format, source, text string
		start, end           int
	}{
		{"txt", "[00:02] plain", "[00:02] plain", -1, 0},
		{"lrc", "[ar:Someone]\n[00:02.05] Hi", "Hi", 2050, 0},
		{"srt", "1\r\n00:00:02,050 --> 00:00:04,100\r\n<i>Hi</i>\r\nthere\r\n\r\n2\r\n00:00:05,000 --> 00:00:06,000\r\nBye", "Hi\nthere\nBye", 2050, 4100},
		{"vtt", "WEBVTT\n\nNOTE ignore\n\ncue1\n00:02.050 --> 00:04.100 align:start\n<v Singer>Hi &amp; bye</v>", "Hi & bye", 2050, 4100},
		{"ttml", `<tt xmlns="http://www.w3.org/ns/ttml"><body><div><p begin="00:00:02.050" dur="2.05s">Hi<br/>there</p></div></body></tt>`, "Hi\nthere", 2050, 4100},
		{"ttml", `<tt><body><p><span begin="2050ms" end="3s">Hi</span> <span begin="3s" end="4s">there</span></p></body></tt>`, "Hi there", 2050, 4000},
	} {
		t.Run(tc.format, func(t *testing.T) {
			got, err := parseUpload(tc.format, tc.source)
			if err != nil || got.Lyrics != tc.text {
				t.Fatalf("%+v %v", got, err)
			}
			if tc.start < 0 {
				if len(got.Lines) > 0 {
					t.Fatal(got)
				}
				return
			}
			line := got.Lines[0]
			if line.StartMS != tc.start || line.EndMS != tc.end {
				t.Fatal(line)
			}
			if strings.Contains(tc.source, "<span") && (len(line.Words) != 2 || line.Words[1].StartMS != 3000 || line.Words[1].Text != "there") {
				t.Fatal(line)
			}
		})
	}
}

func TestInvalidLyricUploads(t *testing.T) {
	for _, tc := range [][2]string{
		{"exe", "plain"}, {"txt", strings.Repeat("x", 128*1024+1)}, {"txt", "\x00"}, {"lrc", "no timestamps"},
		{"srt", "00:00:04,000 --> 00:00:02,000\nBad"}, {"vtt", "WEBVTT\n\nNOTE no lyrics"},
		{"vtt", "00:00.000 --> 00:01.000\nMissing header"}, {"ttml", "<tt><body>"},
		{"ttml", `<tt><body><p>Untimed</p></body></tt>`},
		{"ttml", `<tt><body><p begin="9s">B</p><p begin="1s">A</p></body></tt>`},
	} {
		if _, err := parseUpload(tc[0], tc[1]); err == nil {
			t.Errorf("accepted invalid %s", tc[0])
		}
	}
}
