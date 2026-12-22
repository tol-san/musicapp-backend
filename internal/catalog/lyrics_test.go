package catalog

import "testing"

func TestParseLyrics(t *testing.T) {
	plain := "[Verse]\nFirst line\nSecond line"
	if text, lines, err := parseLyrics(plain); err != nil || text != plain || len(lines) != 0 {
		t.Fatal(text, lines, err)
	}
	text, lines, err := parseLyrics("[ti:Test]\r\n[00:01.2] First\r\n[00:02.34]\n[01:03.005] Last")
	if err != nil || text != "First\n\nLast" || len(lines) != 3 || lines[0].StartMS != 1200 || lines[1].StartMS != 2340 || lines[2].StartMS != 63005 {
		t.Fatal(text, lines, err)
	}
	for _, bad := range []string{" ", "[00:61]a", "[00:01.1234]a", "[00:01]a\nb", "[00:03]a\n[00:01]b", "[00:00]a\n[00:00]b", "[00:00][00:20]a", "[00:01]"} {
		if _, _, err := parseLyrics(bad); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}
