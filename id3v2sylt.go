// Copyright 2015, David Howden
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package tag

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// TimestampFormat identifies the unit used by the timestamps of a
// SynchronizedLyrics frame (ID3v2 SYLT). The values match the "Time stamp
// format" byte defined by the ID3v2 specification.
type TimestampFormat byte

// Time stamp formats defined for ID3v2 SYLT frames.
const (
	// TimestampFormatMPEGFrames is absolute time in MPEG frames (32 bit).
	TimestampFormatMPEGFrames TimestampFormat = 0x01
	// TimestampFormatMilliseconds is absolute time in milliseconds (32 bit).
	TimestampFormatMilliseconds TimestampFormat = 0x02
)

// String returns a string representation of the TimestampFormat.
func (f TimestampFormat) String() string {
	switch f {
	case TimestampFormatMPEGFrames:
		return "MPEG frames"
	case TimestampFormatMilliseconds:
		return "milliseconds"
	}
	return fmt.Sprintf("TimestampFormat(%d)", byte(f))
}

// ContentType identifies the kind of content held by a SynchronizedLyrics
// frame. The values match the "Content type" byte defined by the ID3v2
// specification.
type ContentType byte

// Content types defined for ID3v2 SYLT frames.
const (
	ContentTypeOther             ContentType = 0x00 // other
	ContentTypeLyrics            ContentType = 0x01 // lyrics
	ContentTypeTextTranscription ContentType = 0x02 // text transcription
	ContentTypeMovement          ContentType = 0x03 // movement/part name
	ContentTypeEvents            ContentType = 0x04 // events
	ContentTypeChord             ContentType = 0x05 // chord
	ContentTypeTrivia            ContentType = 0x06 // trivia/"pop up" information
)

// String returns a string representation of the ContentType.
func (c ContentType) String() string {
	switch c {
	case ContentTypeOther:
		return "other"
	case ContentTypeLyrics:
		return "lyrics"
	case ContentTypeTextTranscription:
		return "text transcription"
	case ContentTypeMovement:
		return "movement/part name"
	case ContentTypeEvents:
		return "events"
	case ContentTypeChord:
		return "chord"
	case ContentTypeTrivia:
		return "trivia"
	}
	return fmt.Sprintf("ContentType(%d)", byte(c))
}

// SynchronizedLyric is a single synchronized text segment (typically a word
// or syllable) from a SynchronizedLyrics frame.
type SynchronizedLyric struct {
	// Text is the decoded text segment.
	Text string
	// Timestamp is the raw 32-bit timestamp exactly as stored in the frame.
	// Its unit is given by the enclosing SynchronizedLyrics.TimestampFormat;
	// the value is not converted.
	Timestamp uint32
}

// SynchronizedLyrics is a type which represents the content of an ID3v2 SYLT
// frame (see http://id3.org/id3v2.3.0#sec4.10).
//
// A single SYLT frame describes one language and content description; a tag
// may contain several of them. The timestamps are exposed in their original
// unit so that callers can interpret (or convert) them themselves.
type SynchronizedLyrics struct {
	Language        string              // ISO-639-2 language code (3 characters).
	ContentType     ContentType         // Kind of content (lyrics, transcription, ...).
	Description     string              // Content descriptor (may be empty).
	TimestampFormat TimestampFormat     // Unit used by every Timestamp in Lyrics.
	Lyrics          []SynchronizedLyric // Synchronized text segments, in stored order.
}

// String returns a string representation of the underlying SynchronizedLyrics instance.
func (s SynchronizedLyrics) String() string {
	return fmt.Sprintf("SynchronizedLyrics{Lang: %q, ContentType: %v, Description: %q, TimestampFormat: %v, %d lyrics}",
		s.Language, s.ContentType, s.Description, s.TimestampFormat, len(s.Lyrics))
}

// SynchronizedLyricsMetadata is an interface implemented by Metadata values
// which expose ID3v2 synchronized lyrics (SYLT, or SLT for ID3v2.2).
type SynchronizedLyricsMetadata interface {
	Metadata

	// SynchronizedLyrics returns the synchronized lyrics frames in the order
	// they appear in the tag, or nil if the tag contains none.
	SynchronizedLyrics() []*SynchronizedLyrics
}

var _ SynchronizedLyricsMetadata = metadataID3v2{}

// readSYLTFrame parses the body of a SYLT (or ID3v2.2 SLT) frame:
//
//	Text encoding       $xx
//	Language            $xx xx xx
//	Time stamp format   $xx        (0x01: MPEG frames, 0x02: milliseconds)
//	Content type        $xx
//	Content descriptor  <text string according to encoding> $00 (00)
//	Lyrics/text         <text string according to encoding> $00 (00)
//	Time stamp          $xx xx xx xx
//	... (text + time stamp repeated)
func readSYLTFrame(b []byte) (*SynchronizedLyrics, error) {
	if len(b) == 0 {
		return nil, errors.New("empty frame")
	}
	enc := b[0]
	if enc > encodingUTF8 {
		return nil, fmt.Errorf("invalid text encoding %d", enc)
	}
	b = b[1:]

	if len(b) < 3 {
		return nil, errors.New("truncated frame: missing language")
	}
	lang := string(b[:3])
	b = b[3:]

	if len(b) < 2 {
		return nil, errors.New("truncated frame: missing time stamp format and content type")
	}
	timestampFormat := TimestampFormat(b[0])
	if timestampFormat != TimestampFormatMPEGFrames && timestampFormat != TimestampFormatMilliseconds {
		return nil, fmt.Errorf("invalid time stamp format %d", b[0])
	}
	contentType := ContentType(b[1])
	b = b[2:]

	description, rest, err := readSYLTText(b, enc)
	if err != nil {
		return nil, fmt.Errorf("content descriptor: %v", err)
	}

	result := &SynchronizedLyrics{
		Language:        lang,
		ContentType:     contentType,
		Description:     description,
		TimestampFormat: timestampFormat,
	}

	for len(rest) > 0 {
		text, afterText, err := readSYLTText(rest, enc)
		if err != nil {
			return nil, fmt.Errorf("lyric %d: %v", len(result.Lyrics), err)
		}
		if len(afterText) < 4 {
			return nil, fmt.Errorf("lyric %d: truncated time stamp: expected 4 bytes, got %d", len(result.Lyrics), len(afterText))
		}
		result.Lyrics = append(result.Lyrics, SynchronizedLyric{
			Text:      text,
			Timestamp: binary.BigEndian.Uint32(afterText[:4]),
		})
		rest = afterText[4:]
	}
	return result, nil
}

// readSYLTText reads a terminated string (using the given text encoding) from
// the front of b and returns it along with the remaining bytes.
func readSYLTText(b []byte, enc byte) (string, []byte, error) {
	if enc == encodingUTF16 || enc == encodingUTF16WithBOM {
		// UTF-16 strings are terminated by an aligned 0x0000 code unit.
		for i := 0; i+1 < len(b); i += 2 {
			if b[i] == 0 && b[i+1] == 0 {
				text, err := decodeText(enc, b[:i])
				if err != nil {
					return "", nil, err
				}
				return text, b[i+2:], nil
			}
		}
		return "", nil, errors.New("missing UTF-16 string terminator")
	}

	i := bytes.IndexByte(b, 0)
	if i < 0 {
		return "", nil, errors.New("missing string terminator")
	}
	text, err := decodeText(enc, b[:i])
	if err != nil {
		return "", nil, err
	}
	return text, b[i+1:], nil
}

// SynchronizedLyrics returns the synchronized lyrics frames (SYLT, or SLT for
// ID3v2.2) in the order they appear in the tag, or nil if the tag contains
// none.
func (m metadataID3v2) SynchronizedLyrics() []*SynchronizedLyrics {
	names := make([]string, 0, 1)
	for name, v := range m.frames {
		if _, ok := v.(*SynchronizedLyrics); ok {
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		return nil
	}

	// Duplicate frames are stored as "<name>", "<name>_0", "<name>_1", ...;
	// order them so the original declaration order is preserved.
	sort.Slice(names, func(i, j int) bool {
		baseI, indexI := splitFrameNameIndex(names[i])
		baseJ, indexJ := splitFrameNameIndex(names[j])
		if baseI != baseJ {
			return baseI < baseJ
		}
		return indexI < indexJ
	})

	result := make([]*SynchronizedLyrics, len(names))
	for i, name := range names {
		result[i] = m.frames[name].(*SynchronizedLyrics)
	}
	return result
}

// splitFrameNameIndex splits a frame map key of the form "SYLT_2" into its
// base name and numeric suffix. Keys without a numeric suffix get an index of
// -1, so that they sort before their numbered duplicates.
func splitFrameNameIndex(name string) (string, int) {
	i := strings.LastIndexByte(name, '_')
	if i < 0 {
		return name, -1
	}
	n, err := strconv.Atoi(name[i+1:])
	if err != nil {
		return name, -1
	}
	return name[:i], n
}
