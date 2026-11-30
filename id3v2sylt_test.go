// Copyright 2015, David Howden
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package tag

import (
	"bytes"
	"encoding/binary"
	"reflect"
	"strings"
	"testing"
	"unicode/utf16"
)

// appendSyltSynchsafe appends v as a 4-byte synchsafe (7-bit chunked) integer.
func appendSyltSynchsafe(b []byte, v uint32) []byte {
	return append(b,
		byte(v>>21)&0x7F,
		byte(v>>14)&0x7F,
		byte(v>>7)&0x7F,
		byte(v)&0x7F,
	)
}

// syltTestFrame builds a complete ID3v2 frame (header + body) for the given
// tag version.
func syltTestFrame(version Format, name string, body []byte) []byte {
	b := append([]byte{}, name...)
	switch version {
	case ID3v2_2:
		b = append(b, byte(len(body)>>16), byte(len(body)>>8), byte(len(body)))
		return append(b, body...)
	case ID3v2_3:
		var sz [4]byte
		binary.BigEndian.PutUint32(sz[:], uint32(len(body)))
		b = append(b, sz[:]...)
	case ID3v2_4:
		b = appendSyltSynchsafe(b, uint32(len(body)))
	default:
		panic("unsupported version")
	}
	b = append(b, 0x00, 0x00) // flags
	return append(b, body...)
}

// syltTestTag builds a complete ID3v2 tag (header + frames + padding).
func syltTestTag(version Format, frames ...[]byte) []byte {
	var body []byte
	for _, f := range frames {
		body = append(body, f...)
	}
	body = append(body, make([]byte, 10)...) // padding

	b := []byte("ID3")
	switch version {
	case ID3v2_2:
		b = append(b, 0x02, 0x00)
	case ID3v2_3:
		b = append(b, 0x03, 0x00)
	case ID3v2_4:
		b = append(b, 0x04, 0x00)
	default:
		panic("unsupported version")
	}
	b = append(b, 0x00) // flags
	b = appendSyltSynchsafe(b, uint32(len(body)))
	return append(b, body...)
}

// syltEncodeString encodes s using the given ID3v2 text encoding and appends
// the string terminator (a single 0x00, or an aligned 0x0000 for UTF-16).
func syltEncodeString(s string, enc byte) []byte {
	switch enc {
	case encodingISO8859:
		b := make([]byte, 0, len(s)+1)
		for _, r := range s {
			b = append(b, byte(r)) // callers only pass Latin-1 text
		}
		return append(b, 0x00)
	case encodingUTF8:
		return append([]byte(s), 0x00)
	case encodingUTF16WithBOM, encodingUTF16:
		var bo binary.ByteOrder = binary.BigEndian
		b := []byte{}
		if enc == encodingUTF16WithBOM {
			// Use little-endian with a BOM for the "with BOM" test data.
			bo = binary.LittleEndian
			b = append(b, 0xFF, 0xFE)
		}
		for _, u := range utf16.Encode([]rune(s)) {
			var x [2]byte
			bo.PutUint16(x[:], u)
			b = append(b, x[:]...)
		}
		return append(b, 0x00, 0x00)
	default:
		panic("unsupported encoding")
	}
}

// syltTestBody builds a SYLT frame body:
// encoding, language, timestamp format, content type, descriptor, lyrics.
func syltTestBody(enc byte, lang string, tsf TimestampFormat, ct ContentType, desc string, lyrics []SynchronizedLyric) []byte {
	b := []byte{enc}
	b = append(b, lang...)
	b = append(b, byte(tsf), byte(ct))
	b = append(b, syltEncodeString(desc, enc)...)
	for _, l := range lyrics {
		b = append(b, syltEncodeString(l.Text, enc)...)
		var ts [4]byte
		binary.BigEndian.PutUint32(ts[:], l.Timestamp)
		b = append(b, ts[:]...)
	}
	return b
}

func readSynchronizedLyricsMetadata(t *testing.T, raw []byte) SynchronizedLyricsMetadata {
	t.Helper()
	m, err := ReadFrom(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("ReadFrom: unexpected error: %v", err)
	}
	sm, ok := m.(SynchronizedLyricsMetadata)
	if !ok {
		t.Fatalf("metadata of type %T does not implement SynchronizedLyricsMetadata", m)
	}
	return sm
}

// twoLineLyrics is the fixed two-segment lyric sample used by the tests.
var twoLineLyrics = []SynchronizedLyric{
	{Text: "Hello ", Timestamp: 1000},
	{Text: "world", Timestamp: 2500},
}

func TestReadID3v2SynchronizedLyrics(t *testing.T) {
	for _, version := range []Format{ID3v2_3, ID3v2_4} {
		for _, tsf := range []TimestampFormat{TimestampFormatMPEGFrames, TimestampFormatMilliseconds} {
			t.Run(string(version)+"/"+tsf.String(), func(t *testing.T) {
				sylt := syltTestFrame(version, "SYLT",
					syltTestBody(encodingISO8859, "eng", tsf, ContentTypeLyrics, "desc", twoLineLyrics))

				// A USLT frame in the same tag checks that plain lyrics are
				// still reported exactly as before.
				usltBody := append([]byte{encodingISO8859}, []byte("eng")...)
				usltBody = append(usltBody, []byte("desc")...)
				usltBody = append(usltBody, 0x00)
				usltBody = append(usltBody, []byte("line1\nline2")...)
				uslt := syltTestFrame(version, "USLT", usltBody)

				m := readSynchronizedLyricsMetadata(t, syltTestTag(version, sylt, uslt))

				if got := m.Format(); got != version {
					t.Errorf("Format() = %v, expected %v", got, version)
				}
				if got := m.Lyrics(); got != "line1\nline2" {
					t.Errorf("Lyrics() = %q, expected %q", got, "line1\nline2")
				}

				all := m.SynchronizedLyrics()
				if len(all) != 1 {
					t.Fatalf("len(SynchronizedLyrics()) = %d, expected 1", len(all))
				}
				s := all[0]

				if s.Language != "eng" {
					t.Errorf("Language = %q, expected %q", s.Language, "eng")
				}
				if s.ContentType != ContentTypeLyrics {
					t.Errorf("ContentType = %v, expected %v", s.ContentType, ContentTypeLyrics)
				}
				if s.Description != "desc" {
					t.Errorf("Description = %q, expected %q", s.Description, "desc")
				}
				if s.TimestampFormat != tsf {
					t.Errorf("TimestampFormat = %v, expected %v", s.TimestampFormat, tsf)
				}

				// Order, text and timestamps (raw, unconverted units).
				if !reflect.DeepEqual(s.Lyrics, twoLineLyrics) {
					t.Errorf("Lyrics = %#v, expected %#v", s.Lyrics, twoLineLyrics)
				}

				// The typed value is also exposed through Raw().
				if _, ok := m.Raw()["SYLT"].(*SynchronizedLyrics); !ok {
					t.Errorf("Raw()[SYLT] has type %T, expected *SynchronizedLyrics", m.Raw()["SYLT"])
				}
			})
		}
	}
}

func TestReadID3v2SynchronizedLyricsEncodings(t *testing.T) {
	tests := []struct {
		name   string
		enc    byte
		desc   string
		lyrics []SynchronizedLyric
	}{
		{
			name: "ISO-8859-1", enc: encodingISO8859,
			desc:   "naïve",
			lyrics: []SynchronizedLyric{{Text: "café", Timestamp: 0}, {Text: "über", Timestamp: 42}},
		},
		{
			name: "UTF-16 with BOM", enc: encodingUTF16WithBOM,
			desc:   "歌詞",
			lyrics: []SynchronizedLyric{{Text: "naïve", Timestamp: 0}, {Text: "日本語", Timestamp: 42}},
		},
		{
			name: "UTF-16 BE", enc: encodingUTF16,
			desc:   "歌詞",
			lyrics: []SynchronizedLyric{{Text: "naïve", Timestamp: 0}, {Text: "日本語", Timestamp: 42}},
		},
		{
			name: "UTF-8", enc: encodingUTF8,
			desc:   "歌詞",
			lyrics: []SynchronizedLyric{{Text: "naïve", Timestamp: 0}, {Text: "日本語", Timestamp: 42}},
		},
	}
	for _, tt := range tests {
		for _, version := range []Format{ID3v2_3, ID3v2_4} {
			t.Run(tt.name+"/"+string(version), func(t *testing.T) {
				frame := syltTestFrame(version, "SYLT",
					syltTestBody(tt.enc, "jpn", TimestampFormatMilliseconds, ContentTypeLyrics, tt.desc, tt.lyrics))
				m := readSynchronizedLyricsMetadata(t, syltTestTag(version, frame))

				all := m.SynchronizedLyrics()
				if len(all) != 1 {
					t.Fatalf("len(SynchronizedLyrics()) = %d, expected 1", len(all))
				}
				s := all[0]
				if s.Description != tt.desc {
					t.Errorf("Description = %q, expected %q", s.Description, tt.desc)
				}
				if !reflect.DeepEqual(s.Lyrics, tt.lyrics) {
					t.Errorf("Lyrics = %#v, expected %#v", s.Lyrics, tt.lyrics)
				}
			})
		}
	}
}

func TestReadID3v2SynchronizedLyricsMultipleFrames(t *testing.T) {
	version := ID3v2_4
	f1 := syltTestFrame(version, "SYLT",
		syltTestBody(encodingISO8859, "eng", TimestampFormatMilliseconds, ContentTypeLyrics, "one",
			[]SynchronizedLyric{{Text: "first", Timestamp: 10}}))
	f2 := syltTestFrame(version, "SYLT",
		syltTestBody(encodingISO8859, "fra", TimestampFormatMPEGFrames, ContentTypeTextTranscription, "deux",
			[]SynchronizedLyric{{Text: "second", Timestamp: 20}}))
	f3 := syltTestFrame(version, "SYLT",
		syltTestBody(encodingISO8859, "deu", TimestampFormatMilliseconds, ContentTypeEvents, "drei",
			[]SynchronizedLyric{{Text: "third", Timestamp: 30}}))

	m := readSynchronizedLyricsMetadata(t, syltTestTag(version, f1, f2, f3))

	all := m.SynchronizedLyrics()
	if len(all) != 3 {
		t.Fatalf("len(SynchronizedLyrics()) = %d, expected 3", len(all))
	}
	want := []struct {
		lang string
		ct   ContentType
		tsf  TimestampFormat
		text string
	}{
		{"eng", ContentTypeLyrics, TimestampFormatMilliseconds, "first"},
		{"fra", ContentTypeTextTranscription, TimestampFormatMPEGFrames, "second"},
		{"deu", ContentTypeEvents, TimestampFormatMilliseconds, "third"},
	}
	for i, w := range want {
		s := all[i]
		if s.Language != w.lang || s.ContentType != w.ct || s.TimestampFormat != w.tsf {
			t.Errorf("frame %d = lang %q, type %v, format %v; expected %q, %v, %v",
				i, s.Language, s.ContentType, s.TimestampFormat, w.lang, w.ct, w.tsf)
		}
		if len(s.Lyrics) != 1 || s.Lyrics[0].Text != w.text {
			t.Errorf("frame %d lyrics = %#v, expected single text %q", i, s.Lyrics, w.text)
		}
	}

	// Raw must keep distinct keys for the three frames.
	if _, ok := m.Raw()["SYLT"]; !ok {
		t.Error("Raw() is missing SYLT")
	}
	if _, ok := m.Raw()["SYLT_0"]; !ok {
		t.Error("Raw() is missing SYLT_0")
	}
	if _, ok := m.Raw()["SYLT_1"]; !ok {
		t.Error("Raw() is missing SYLT_1")
	}
}

func TestReadID3v2SynchronizedLyricsID3v22(t *testing.T) {
	frame := syltTestFrame(ID3v2_2, "SLT",
		syltTestBody(encodingISO8859, "eng", TimestampFormatMilliseconds, ContentTypeLyrics, "",
			[]SynchronizedLyric{{Text: "legacy", Timestamp: 7}}))
	m := readSynchronizedLyricsMetadata(t, syltTestTag(ID3v2_2, frame))

	all := m.SynchronizedLyrics()
	if len(all) != 1 {
		t.Fatalf("len(SynchronizedLyrics()) = %d, expected 1", len(all))
	}
	if got := all[0].Lyrics; !reflect.DeepEqual(got, []SynchronizedLyric{{Text: "legacy", Timestamp: 7}}) {
		t.Errorf("Lyrics = %#v", got)
	}
}

func TestReadID3v2SynchronizedLyricsAbsent(t *testing.T) {
	version := ID3v2_3
	m := readSynchronizedLyricsMetadata(t, syltTestTag(version,
		syltTestFrame(version, "TIT2", append([]byte{encodingISO8859}, []byte("Title")...))))

	if got := m.SynchronizedLyrics(); got != nil {
		t.Errorf("SynchronizedLyrics() = %#v, expected nil", got)
	}
}

func TestReadSYLTFrameEmptyText(t *testing.T) {
	// Empty descriptor and one empty lyric segment followed by a timestamp:
	// both must decode to "", not be dropped or error.
	body := syltTestBody(encodingISO8859, "eng", TimestampFormatMilliseconds, ContentTypeLyrics, "",
		[]SynchronizedLyric{
			{Text: "", Timestamp: 0},
			{Text: "after", Timestamp: 5},
		})
	s, err := readSYLTFrame(body)
	if err != nil {
		t.Fatalf("readSYLTFrame: unexpected error: %v", err)
	}
	if s.Description != "" {
		t.Errorf("Description = %q, expected empty", s.Description)
	}
	want := []SynchronizedLyric{{Text: "", Timestamp: 0}, {Text: "after", Timestamp: 5}}
	if !reflect.DeepEqual(s.Lyrics, want) {
		t.Errorf("Lyrics = %#v, expected %#v", s.Lyrics, want)
	}
}

func TestReadSYLTFrameErrors(t *testing.T) {
	full := syltTestBody(encodingISO8859, "eng", TimestampFormatMilliseconds, ContentTypeLyrics, "d",
		[]SynchronizedLyric{{Text: "word", Timestamp: 1}})

	tests := []struct {
		name    string
		body    []byte
		wantSub string
	}{
		{"empty", nil, "empty frame"},
		{"bad encoding", append([]byte{0x09}, full[1:]...), "invalid text encoding"},
		{"short language", []byte{encodingISO8859, 'e', 'n'}, "missing language"},
		{"missing format", []byte{encodingISO8859, 'e', 'n', 'g'}, "missing time stamp format"},
		{"bad timestamp format", append([]byte{encodingISO8859, 'e', 'n', 'g', 0x03}, full[5:]...), "invalid time stamp format"},
		{"missing descriptor terminator", []byte{encodingISO8859, 'e', 'n', 'g', 0x02, 0x01, 'x'}, "content descriptor"},
		{"truncated timestamp", full[:len(full)-2], "truncated time stamp"},
		{"missing text terminator", append(append([]byte{}, full[:len(full)-4]...), 0x01, 0x02, 0x03), "lyric 0"},
		// A UTF-16 encoded frame that claims an odd number of bytes inside a
		// segment (no aligned 0x0000 terminator) must be rejected.
		{"odd UTF-16 text", []byte{encodingUTF16, 'e', 'n', 'g', 0x02, 0x01, 0x00, 'a'}, "content descriptor"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := readSYLTFrame(tt.body); err == nil {
				t.Fatalf("readSYLTFrame returned nil error, expected one containing %q", tt.wantSub)
			} else if !strings.Contains(err.Error(), tt.wantSub) {
				t.Errorf("error = %q, expected it to contain %q", err, tt.wantSub)
			}
		})
	}
}

// TestReadID3v2SynchronizedLyricsBadFrame checks that a malformed SYLT frame
// surfaces as a read error instead of being silently ignored.
func TestReadID3v2SynchronizedLyricsBadFrame(t *testing.T) {
	version := ID3v2_3
	// Descriptor "d", one lyric "word", then only 2 of 4 timestamp bytes.
	body := syltTestBody(encodingISO8859, "eng", TimestampFormatMilliseconds, ContentTypeLyrics, "d",
		[]SynchronizedLyric{{Text: "word", Timestamp: 1}})
	frame := syltTestFrame(version, "SYLT", body[:len(body)-2])
	raw := syltTestTag(version, frame)

	if _, err := ReadFrom(bytes.NewReader(raw)); err == nil {
		t.Fatal("ReadFrom returned nil error for a truncated SYLT frame")
	} else if !strings.Contains(err.Error(), "SYLT") {
		t.Errorf("error = %q, expected it to mention SYLT", err)
	}
}

// TestReadDSFSynchronizedLyrics checks that synchronized lyrics reached
// through a DSF container are exposed by the wrapper metadata.
func TestReadDSFSynchronizedLyrics(t *testing.T) {
	version := ID3v2_4
	frame := syltTestFrame(version, "SYLT",
		syltTestBody(encodingISO8859, "eng", TimestampFormatMilliseconds, ContentTypeLyrics, "",
			twoLineLyrics))
	id3 := syltTestTag(version, frame)

	// DSF header: "DSD ", 16 skipped bytes, then a little-endian uint64
	// pointing at the ID3 tag.
	const id3Offset = 4 + 16 + 8
	b := []byte("DSD ")
	b = append(b, make([]byte, 16)...)
	var ptr [8]byte
	binary.LittleEndian.PutUint64(ptr[:], id3Offset)
	b = append(b, ptr[:]...)
	b = append(b, id3...)

	m, err := ReadFrom(bytes.NewReader(b))
	if err != nil {
		t.Fatalf("ReadFrom: unexpected error: %v", err)
	}
	if got := m.FileType(); got != DSF {
		t.Fatalf("FileType() = %v, expected %v", got, DSF)
	}
	sm, ok := m.(SynchronizedLyricsMetadata)
	if !ok {
		t.Fatalf("metadata of type %T does not implement SynchronizedLyricsMetadata", m)
	}
	all := sm.SynchronizedLyrics()
	if len(all) != 1 {
		t.Fatalf("len(SynchronizedLyrics()) = %d, expected 1", len(all))
	}
	if !reflect.DeepEqual(all[0].Lyrics, twoLineLyrics) {
		t.Errorf("Lyrics = %#v, expected %#v", all[0].Lyrics, twoLineLyrics)
	}
}
