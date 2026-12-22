package main

import (
	"encoding/json"
	"testing"
)

func TestTimedLines(t *testing.T) {
	src, play, e := parse([]byte("[ar:Test]\n[00:02.1]second\n[00:01.001]first\n[00:02.10]also"))
	if e != nil || src != "[00:01.001] first\n[00:02.100] second also" {
		t.Fatal(src, e)
	}
	var p struct {
		Format string
		Lines  []cue
	}
	if json.Unmarshal([]byte(play), &p) != nil || p.Format != "lrc" || len(p.Lines) != 2 || p.Lines[1].MS != 2100 {
		t.Fatal(play)
	}
	if _, _, err := parse([]byte("untimed")); err == nil {
		t.Fatal("accepted untimed input")
	}
}
