package catalog

import (
	"encoding/xml"
	"errors"
	"io"
	"strings"
)

var invalidTTML = errors.New("Invalid TTML. Use timed paragraphs or timed spans inside paragraphs.")

// Music TTML uses song-relative timestamps on paragraphs and word spans.
func xmlTiming(element xml.StartElement) (start, end int, timed bool, err error) {
	var duration int
	for _, attr := range element.Attr {
		switch attr.Name.Local {
		case "begin":
			start, err = milliseconds(attr.Value, true)
			timed = true
		case "end":
			end, err = milliseconds(attr.Value, true)
			if end == 0 {
				return 0, 0, false, invalidTTML
			}
		case "dur":
			duration, err = milliseconds(attr.Value, true)
			if duration == 0 {
				return 0, 0, false, invalidTTML
			}
		}
		if err != nil {
			return
		}
	}
	if end == 0 && duration > 0 {
		end = start + duration
	}
	if end != 0 && end <= start {
		err = invalidTTML
	}
	return
}

func parseTTML(source string) ([]lyricLine, error) {
	decoder := xml.NewDecoder(strings.NewReader(source))
	var lines []lyricLine
	var line lyricLine
	var text strings.Builder
	var word lyricWord
	var timed, root bool
	depth, body, paragraph, span, offset := 0, 0, 0, 0, 0
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, invalidTTML
		}
		switch t := token.(type) {
		case xml.Directive:
			return nil, invalidTTML
		case xml.StartElement:
			depth++
			if depth > 64 {
				return nil, invalidTTML
			}
			if depth == 1 {
				if root || t.Name.Local != "tt" {
					return nil, invalidTTML
				}
				root = true
			}
			switch t.Name.Local {
			case "body":
				body = depth
			case "p":
				if body == 0 || paragraph != 0 {
					return nil, invalidTTML
				}
				paragraph = depth
				text.Reset()
				line = lyricLine{}
				line.StartMS, line.EndMS, timed, err = xmlTiming(t)
				if err != nil {
					return nil, err
				}
			case "br":
				if paragraph != 0 {
					text.WriteByte('\n')
				}
			case "span":
				if paragraph == 0 {
					continue
				}
				start, end, hasTime, e := xmlTiming(t)
				if e != nil {
					return nil, e
				}
				if hasTime {
					if span != 0 {
						return nil, invalidTTML
					}
					span, offset = depth, text.Len()
					word = lyricWord{StartMS: start, EndMS: end}
				}
			}
		case xml.CharData:
			if depth == 0 && strings.TrimSpace(string(t)) != "" {
				return nil, invalidTTML
			}
			if paragraph != 0 {
				text.Write(t)
			}
		case xml.EndElement:
			if depth == span {
				word.Text = strings.TrimSpace(text.String()[offset:])
				if word.Text != "" {
					if !timed && len(line.Words) == 0 {
						line.StartMS = word.StartMS
					}
					if word.StartMS < line.StartMS || (line.EndMS > 0 && word.StartMS >= line.EndMS) || (len(line.Words) > 0 && word.StartMS < line.Words[len(line.Words)-1].StartMS) {
						return nil, invalidTTML
					}
					line.Words = append(line.Words, word)
				}
				span = 0
			}
			if depth == paragraph {
				if !timed && len(line.Words) == 0 {
					return nil, invalidTTML
				}
				if line.EndMS == 0 && len(line.Words) > 0 {
					line.EndMS = line.Words[len(line.Words)-1].EndMS
				}
				line.Text = strings.TrimSpace(text.String())
				lines = append(lines, line)
				paragraph = 0
			}
			if depth == body {
				body = 0
			}
			depth--
		}
	}
	return lines, nil
}
