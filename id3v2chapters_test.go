// Copyright 2015, David Howden
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package tag

import (
	"bytes"
	"encoding/binary"
	"strings"
	"testing"
	"time"
)

// appendSynchsafe appends v as a 4-byte synchsafe (7-bit chunked) integer.
func appendSynchsafe(b []byte, v uint32) []byte {
	return append(b,
		byte(v>>21)&0x7F,
		byte(v>>14)&0x7F,
		byte(v>>7)&0x7F,
		byte(v)&0x7F,
	)
}

// id3v2TestFrame builds a complete ID3v2 frame (header + body) for the given
// tag version. It is used both for top-level frames and for the nested
// sub-frames embedded in CHAP/CTOC bodies.
func id3v2TestFrame(version Format, name string, body []byte) []byte {
	b := append([]byte{}, name...)
	switch version {
	case ID3v2_3:
		var sz [4]byte
		binary.BigEndian.PutUint32(sz[:], uint32(len(body)))
		b = append(b, sz[:]...)
	case ID3v2_4:
		b = appendSynchsafe(b, uint32(len(body)))
	default:
		panic("unsupported version")
	}
	b = append(b, 0x00, 0x00) // flags
	return append(b, body...)
}

// id3v2TestTag builds a complete ID3v2 tag (header + frames + padding).
func id3v2TestTag(version Format, frames ...[]byte) []byte {
	var body []byte
	for _, f := range frames {
		body = append(body, f...)
	}
	body = append(body, make([]byte, 10)...) // padding

	b := []byte("ID3")
	switch version {
	case ID3v2_3:
		b = append(b, 0x03, 0x00)
	case ID3v2_4:
		b = append(b, 0x04, 0x00)
	default:
		panic("unsupported version")
	}
	b = append(b, 0x00) // flags
	b = appendSynchsafe(b, uint32(len(body)))
	return append(b, body...)
}

// chapTestBody builds a CHAP frame body with the given element ID, start/end
// milliseconds, start/end byte offsets and embedded sub-frames.
func chapTestBody(id string, startMS, endMS, startOff, endOff uint32, subframes ...[]byte) []byte {
	b := append([]byte(id), 0x00)
	var t [16]byte
	binary.BigEndian.PutUint32(t[0:4], startMS)
	binary.BigEndian.PutUint32(t[4:8], endMS)
	binary.BigEndian.PutUint32(t[8:12], startOff)
	binary.BigEndian.PutUint32(t[12:16], endOff)
	b = append(b, t[:]...)
	for _, f := range subframes {
		b = append(b, f...)
	}
	return b
}

// ctocTestBody builds a CTOC frame body with the given element ID, flags,
// child element IDs and embedded sub-frames.
func ctocTestBody(id string, flags byte, childIDs []string, subframes ...[]byte) []byte {
	b := append([]byte(id), 0x00)
	b = append(b, flags, byte(len(childIDs)))
	for _, c := range childIDs {
		b = append(b, c...)
		b = append(b, 0x00)
	}
	for _, f := range subframes {
		b = append(b, f...)
	}
	return b
}

// tit2TestFrame builds a TIT2 frame (ISO-8859-1 encoded) for the given version.
func tit2TestFrame(version Format, title string) []byte {
	return id3v2TestFrame(version, "TIT2", append([]byte{0x00}, title...))
}

const chapterOffsetUnset = 0xFFFFFFFF

// twoChapterTag builds the fixed sample tag used by the chapter tests: an
// album TIT2 frame, one top-level ordered CTOC ("toc") referencing chapters
// "ch1" and "ch2", and two CHAP frames (declared out of order to exercise
// timeline sorting).
func twoChapterTag(version Format) []byte {
	toc := id3v2TestFrame(version, "CTOC",
		ctocTestBody("toc", 0x03, []string{"ch1", "ch2"}))

	ch1 := id3v2TestFrame(version, "CHAP",
		chapTestBody("ch1", 0, 60000, chapterOffsetUnset, chapterOffsetUnset,
			tit2TestFrame(version, "Intro")))

	ch2 := id3v2TestFrame(version, "CHAP",
		chapTestBody("ch2", 60000, 120000, 1000, 2000,
			tit2TestFrame(version, "The Story")))

	return id3v2TestTag(version,
		tit2TestFrame(version, "Audio Book"),
		ch2, toc, ch1, // deliberately unordered
	)
}

func readChapterMetadata(t *testing.T, tag []byte) ChapterMetadata {
	t.Helper()
	m, err := ReadFrom(bytes.NewReader(tag))
	if err != nil {
		t.Fatalf("ReadFrom: unexpected error: %v", err)
	}
	cm, ok := m.(ChapterMetadata)
	if !ok {
		t.Fatalf("metadata of type %T does not implement ChapterMetadata", m)
	}
	return cm
}

func TestReadID3v2Chapters(t *testing.T) {
	for _, version := range []Format{ID3v2_3, ID3v2_4} {
		t.Run(string(version), func(t *testing.T) {
			m := readChapterMetadata(t, twoChapterTag(version))

			// Regular metadata behaviour is preserved.
			if got := m.Title(); got != "Audio Book" {
				t.Errorf("Title() = %q, expected %q", got, "Audio Book")
			}
			if got := m.Format(); got != version {
				t.Errorf("Format() = %v, expected %v", got, version)
			}

			// Chapter timeline, sorted by start time.
			chapters := m.Chapters()
			if len(chapters) != 2 {
				t.Fatalf("len(Chapters()) = %d, expected 2", len(chapters))
			}

			c1 := chapters[0]
			if c1.ID != "ch1" {
				t.Errorf("chapters[0].ID = %q, expected %q", c1.ID, "ch1")
			}
			if c1.StartTime != 0 || c1.EndTime != 60*time.Second {
				t.Errorf("ch1 times = %v-%v, expected 0s-1m0s", c1.StartTime, c1.EndTime)
			}
			if c1.HasStartOffset || c1.HasEndOffset {
				t.Errorf("ch1 offsets should be unset, got %+v", c1)
			}
			if c1.Title != "Intro" {
				t.Errorf("ch1.Title = %q, expected %q", c1.Title, "Intro")
			}

			c2 := chapters[1]
			if c2.ID != "ch2" {
				t.Errorf("chapters[1].ID = %q, expected %q", c2.ID, "ch2")
			}
			if c2.StartTime != 60*time.Second || c2.EndTime != 120*time.Second {
				t.Errorf("ch2 times = %v-%v, expected 1m0s-2m0s", c2.StartTime, c2.EndTime)
			}
			if !c2.HasStartOffset || c2.StartOffset != 1000 || !c2.HasEndOffset || c2.EndOffset != 2000 {
				t.Errorf("ch2 offsets = %v/%v (set: %v/%v), expected 1000/2000",
					c2.StartOffset, c2.EndOffset, c2.HasStartOffset, c2.HasEndOffset)
			}
			if c2.Title != "The Story" {
				t.Errorf("ch2.Title = %q, expected %q", c2.Title, "The Story")
			}

			// Table of contents hierarchy.
			toc := m.ChapterTOC()
			if len(toc) != 1 {
				t.Fatalf("len(ChapterTOC()) = %d, expected 1", len(toc))
			}
			root := toc[0]
			if root.ID != "toc" || !root.TopLevel || !root.Ordered {
				t.Errorf("root TOC = %+v, expected ID toc, top-level and ordered", root)
			}
			if len(root.Entries) != 2 {
				t.Fatalf("len(root.Entries) = %d, expected 2", len(root.Entries))
			}
			for i, id := range []string{"ch1", "ch2"} {
				e := root.Entries[i]
				if e.ID != id || e.Chapter == nil || e.Chapter.ID != id || e.TOC != nil {
					t.Errorf("root.Entries[%d] = %+v, expected chapter entry %q", i, e, id)
				}
			}
		})
	}
}

func TestReadID3v2NoChapters(t *testing.T) {
	for _, version := range []Format{ID3v2_3, ID3v2_4} {
		tag := id3v2TestTag(version, tit2TestFrame(version, "No Chapters Here"))
		m := readChapterMetadata(t, tag)
		if got := m.Chapters(); got != nil {
			t.Errorf("[%v] Chapters() = %v, expected nil", version, got)
		}
		if got := m.ChapterTOC(); got != nil {
			t.Errorf("[%v] ChapterTOC() = %v, expected nil", version, got)
		}
		if got := m.Title(); got != "No Chapters Here" {
			t.Errorf("[%v] Title() = %q, expected %q", version, got, "No Chapters Here")
		}
	}
}

func TestReadID3v2NestedChapterTOC(t *testing.T) {
	for _, version := range []Format{ID3v2_3, ID3v2_4} {
		t.Run(string(version), func(t *testing.T) {
			// top-level TOC -> nested TOC -> two chapters.
			nested := id3v2TestFrame(version, "CTOC",
				ctocTestBody("sub", 0x01, []string{"ch1", "ch2"}))
			top := id3v2TestFrame(version, "CTOC",
				ctocTestBody("top", 0x02, []string{"sub"}))
			ch1 := id3v2TestFrame(version, "CHAP",
				chapTestBody("ch1", 0, 1000, chapterOffsetUnset, chapterOffsetUnset))
			ch2 := id3v2TestFrame(version, "CHAP",
				chapTestBody("ch2", 1000, 2000, chapterOffsetUnset, chapterOffsetUnset))

			m := readChapterMetadata(t, id3v2TestTag(version, top, nested, ch1, ch2))

			toc := m.ChapterTOC()
			if len(toc) != 1 || toc[0].ID != "top" {
				t.Fatalf("ChapterTOC() = %+v, expected single root %q", toc, "top")
			}
			if len(toc[0].Entries) != 1 || toc[0].Entries[0].TOC == nil {
				t.Fatalf("root entries = %+v, expected single nested TOC entry", toc[0].Entries)
			}
			sub := toc[0].Entries[0].TOC
			if sub.ID != "sub" || sub.TopLevel || !sub.Ordered {
				t.Errorf("nested TOC = %+v, expected ID sub, not top-level, ordered", sub)
			}
			if len(sub.Entries) != 2 || sub.Entries[0].Chapter.ID != "ch1" || sub.Entries[1].Chapter.ID != "ch2" {
				t.Errorf("nested TOC entries = %+v, expected ch1, ch2", sub.Entries)
			}
		})
	}
}

func TestReadID3v2ChapterErrors(t *testing.T) {
	tests := []struct {
		name   string
		frames func(version Format) [][]byte
		err    string
	}{
		{
			name: "duplicate chapter element ID",
			frames: func(v Format) [][]byte {
				return [][]byte{
					id3v2TestFrame(v, "CHAP", chapTestBody("ch1", 0, 1000, chapterOffsetUnset, chapterOffsetUnset)),
					id3v2TestFrame(v, "CHAP", chapTestBody("ch1", 1000, 2000, chapterOffsetUnset, chapterOffsetUnset)),
				}
			},
			err: `duplicate chapter element ID "ch1"`,
		},
		{
			name: "duplicate toc element ID",
			frames: func(v Format) [][]byte {
				return [][]byte{
					id3v2TestFrame(v, "CTOC", ctocTestBody("toc", 0x03, nil)),
					id3v2TestFrame(v, "CTOC", ctocTestBody("toc", 0x03, nil)),
				}
			},
			err: `duplicate table of contents element ID "toc"`,
		},
		{
			name: "missing chapter reference",
			frames: func(v Format) [][]byte {
				return [][]byte{
					id3v2TestFrame(v, "CTOC", ctocTestBody("toc", 0x03, []string{"ch1", "nope"})),
					id3v2TestFrame(v, "CHAP", chapTestBody("ch1", 0, 1000, chapterOffsetUnset, chapterOffsetUnset)),
				}
			},
			err: `table of contents "toc" references unknown element ID "nope"`,
		},
		{
			name: "cyclic table of contents",
			frames: func(v Format) [][]byte {
				return [][]byte{
					id3v2TestFrame(v, "CTOC", ctocTestBody("a", 0x02, []string{"b"})),
					id3v2TestFrame(v, "CTOC", ctocTestBody("b", 0x00, []string{"a"})),
				}
			},
			err: "cyclic table of contents",
		},
		{
			name: "self-referencing table of contents",
			frames: func(v Format) [][]byte {
				return [][]byte{
					id3v2TestFrame(v, "CTOC", ctocTestBody("a", 0x02, []string{"a"})),
				}
			},
			err: "cyclic table of contents",
		},
		{
			name: "truncated nested frame in chapter",
			frames: func(v Format) [][]byte {
				// 16 bytes of time/offset data followed by a partial nested frame header.
				body := append(chapTestBody("ch1", 0, 1000, chapterOffsetUnset, chapterOffsetUnset),
					'T', 'I', 'T', '2', 0x00)
				return [][]byte{id3v2TestFrame(v, "CHAP", body)}
			},
			err: "truncated nested frame",
		},
		{
			name: "nested frame size exceeds chapter body",
			frames: func(v Format) [][]byte {
				nested := id3v2TestFrame(v, "TIT2", []byte{0x00, 'x'})
				// Corrupt the nested frame size to claim more than remains.
				body := chapTestBody("ch1", 0, 1000, chapterOffsetUnset, chapterOffsetUnset)
				n := len(body)
				body = append(body, nested...)
				// nested frame size field starts at n+4 (after the 4-byte ID).
				for i := 0; i < 4; i++ {
					body[n+4+i] = 0x7F
				}
				return [][]byte{id3v2TestFrame(v, "CHAP", body)}
			},
			err: "truncated nested frame",
		},
		{
			name: "truncated chapter times",
			frames: func(v Format) [][]byte {
				body := append([]byte("ch1"), 0x00, 0x00, 0x00, 0x00) // only 3 of 16 time/offset bytes
				return [][]byte{id3v2TestFrame(v, "CHAP", body)}
			},
			err: `CHAP frame "ch1" truncated`,
		},
		{
			name: "truncated toc child list",
			frames: func(v Format) [][]byte {
				body := append([]byte("toc"), 0x00, 0x03, 0x02) // declares 2 children
				body = append(body, []byte("ch1")...)
				body = append(body, 0x00) // only 1 child present
				return [][]byte{id3v2TestFrame(v, "CTOC", body)}
			},
			err: `CTOC frame "toc" truncated`,
		},
		{
			name: "chapter missing element id terminator",
			frames: func(v Format) [][]byte {
				return [][]byte{id3v2TestFrame(v, "CHAP", []byte("ch1"))}
			},
			err: "missing element ID terminator",
		},
	}

	for _, tt := range tests {
		for _, version := range []Format{ID3v2_3, ID3v2_4} {
			t.Run(string(version)+"/"+tt.name, func(t *testing.T) {
				tag := id3v2TestTag(version, tt.frames(version)...)
				m, err := ReadFrom(bytes.NewReader(tag))
				if err == nil {
					t.Fatalf("ReadFrom: expected error containing %q, got metadata %+v", tt.err, m.Raw())
				}
				if !strings.Contains(err.Error(), tt.err) {
					t.Errorf("ReadFrom error = %q, expected it to contain %q", err, tt.err)
				}
			})
		}
	}
}
