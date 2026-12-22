package catalog

import (
	"errors"
	"fmt"
	"html"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

func parseUpload(format, source string) (lyricPlayback, error) {
	data := lyricPlayback{Format: strings.ToLower(format)}
	if len(source) > 128*1024 || !utf8.ValidString(source) || strings.ContainsRune(source, 0) || strings.TrimSpace(source) == "" {
		return data, errors.New("Choose a non-empty UTF-8 lyrics file up to 128 KiB.")
	}
	source = strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(source, "\r\n", "\n"), "\r", "\n"))
	var err error
	switch data.Format {
	case "txt":
		data.Lyrics = source
	case "", "lrc":
		data.Lyrics, data.Lines, err = parseLyrics(source)
		if err == nil && len(data.Lines) == 0 {
			if data.Format == "lrc" {
				return data, errors.New("LRC lyrics need timestamps. Use TXT for plain lyrics.")
			}
			data.Format = "txt"
		} else {
			data.Format = "lrc"
		}
	case "vtt", "srt":
		data.Lines, err = parseSubtitles(source, data.Format == "vtt")
	case "ttml":
		data.Lines, err = parseTTML(source)
	default:
		return data, errors.New("Choose a TXT, LRC, SRT, VTT or TTML file.")
	}
	if err != nil {
		return data, err
	}
	if data.Lyrics != "" {
		return data, nil
	}
	if len(data.Lines) == 0 || len(data.Lines) > 1000 {
		return data, errors.New("Provide 1 to 1000 timed lyric lines.")
	}
	texts := make([]string, len(data.Lines))
	for i, line := range data.Lines {
		if line.Text == "" || line.StartMS < 0 || (line.EndMS != 0 && line.EndMS <= line.StartMS) || (i > 0 && line.StartMS <= data.Lines[i-1].StartMS) {
			return data, fmt.Errorf("Check the text and timing of cue %d. Start times must increase.", i+1)
		}
		texts[i] = line.Text
	}
	data.Lyrics = strings.Join(texts, "\n")
	return data, nil
}

var clockTime = regexp.MustCompile(`^(?:(\d{1,4}):)?(\d{1,2}):([0-5]\d)(?:[.,](\d{1,9}))?$`)
var offsetTime = regexp.MustCompile(`^(\d{1,8}(?:\.\d+)?)(ms|s|m|h)$`)

func milliseconds(value string, ttml bool) (int, error) {
	if ttml {
		if m := offsetTime.FindStringSubmatch(value); m != nil {
			n, _ := strconv.ParseFloat(m[1], 64)
			n *= map[string]float64{"ms": 1, "s": 1000, "m": 60000, "h": 3600000}[m[2]]
			if n <= 2147483647 {
				return int(n + 0.5), nil
			}
		}
	}
	m := clockTime.FindStringSubmatch(value)
	if m != nil && (ttml || len(m[4]) == 3) {
		h, _ := strconv.Atoi(m[1])
		min, _ := strconv.Atoi(m[2])
		sec, _ := strconv.Atoi(m[3])
		ms, _ := strconv.Atoi((m[4] + "000")[:3])
		if min < 60 && h < 596 {
			return ((h*60+min)*60+sec)*1000 + ms, nil
		}
	}
	return 0, errors.New("Invalid or unsupported lyric timestamp.")
}

var cueBreak = regexp.MustCompile(`\n[ \t]*\n+`)
var captionTag = regexp.MustCompile(`(?i)</?(?:[bisu]|font|ruby|rt|lang|c|v)(?:[. \t][^<>]*)?>|<\d[\d:.]*>`)

func parseSubtitles(source string, vtt bool) ([]lyricLine, error) {
	blocks := cueBreak.Split(source, -1)
	if vtt {
		header, _, _ := strings.Cut(blocks[0], "\n")
		if (header != "WEBVTT" && !strings.HasPrefix(header, "WEBVTT ") && !strings.HasPrefix(header, "WEBVTT\t")) || strings.Contains(blocks[0], "-->") {
			return nil, errors.New("Expected a WEBVTT header followed by a blank line.")
		}
		blocks = blocks[1:]
	}
	var lines []lyricLine
	for i, block := range blocks {
		rows := strings.Split(strings.TrimSpace(block), "\n")
		if vtt && (rows[0] == "STYLE" || rows[0] == "REGION" || rows[0] == "NOTE" || strings.HasPrefix(rows[0], "NOTE ") || strings.HasPrefix(rows[0], "NOTE\t")) {
			continue
		}
		if !strings.Contains(rows[0], "-->") {
			rows = rows[1:]
		}
		bad := fmt.Errorf("Invalid subtitle cue %d. Check timestamps and blank lines.", i+1)
		if len(rows) < 2 {
			return nil, bad
		}
		a, b, ok := strings.Cut(rows[0], "-->")
		fields := strings.Fields(b)
		if !ok || len(fields) == 0 {
			return nil, bad
		}
		start, e1 := milliseconds(strings.TrimSpace(a), false)
		end, e2 := milliseconds(fields[0], false)
		text := strings.Join(rows[1:], "\n")
		if e1 != nil || e2 != nil || end <= start || strings.Contains(text, "-->") {
			return nil, bad
		}
		text = strings.TrimSpace(html.UnescapeString(captionTag.ReplaceAllString(text, "")))
		lines = append(lines, lyricLine{StartMS: start, EndMS: end, Text: text})
	}
	return lines, nil
}
