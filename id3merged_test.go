// Copyright 2026, David Howden
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package tag

import (
	"bytes"
	"io"
	"reflect"
	"strings"
	"testing"
)

// --- synthetic MP3 fixture builders ---------------------------------------

// id3v23TextFrame builds an ID3v2.3 text information frame (ISO-8859-1).
func id3v23TextFrame(id, text string) []byte {
	data := append([]byte{encodingISO8859}, []byte(text)...)
	b := []byte(id)
	b = append(b, byte(len(data)>>24), byte(len(data)>>16), byte(len(data)>>8), byte(len(data)))
	b = append(b, 0, 0) // frame flags
	return append(b, data...)
}

// id3v23Tag wraps frames in an ID3v2.3 tag with the given declared tag size.
// When declaredSize is 0 the actual body length is used.
func id3v23Tag(declaredSize uint, frames ...[]byte) []byte {
	body := []byte{}
	for _, f := range frames {
		body = append(body, f...)
	}
	size := declaredSize
	if size == 0 {
		size = uint(len(body))
	}
	header := []byte{'I', 'D', '3', 3, 0, 0}
	header = append(header,
		byte(size>>21), byte(size>>14), byte(size>>7), byte(size)) // synchsafe
	return append(header, body...)
}

// fixedZeroPadded truncates s to n bytes and zero-pads the remainder.
func fixedZeroPadded(s string, n int) []byte {
	b := make([]byte, n)
	copy(b, s)
	return b
}

// id3v1Tag builds a 128-byte ID3v1.1 tag (track number in the comment area).
func id3v1Tag(title, artist, album, year, comment string, track int, genreID byte) []byte {
	b := []byte("TAG")
	b = append(b, fixedZeroPadded(title, 30)...)
	b = append(b, fixedZeroPadded(artist, 30)...)
	b = append(b, fixedZeroPadded(album, 30)...)
	b = append(b, fixedZeroPadded(year, 4)...)

	commentArea := make([]byte, 30)
	c := fixedZeroPadded(comment, 28)
	copy(commentArea, c)
	commentArea[28] = 0
	commentArea[29] = byte(track)
	b = append(b, commentArea...)

	b = append(b, genreID)
	return b
}

var audioPadding = append([]byte{0xFF, 0xFB, 0x90, 0x64}, make([]byte, 32)...)

// --- tests -----------------------------------------------------------------

// TestReadMergedID3TagsDualTag covers a file carrying both tag versions, with
// a same-name conflict (title, genre) and a missing ID3v2 artist that must be
// filled in from ID3v1.
func TestReadMergedID3TagsDualTag(t *testing.T) {
	v2 := id3v23Tag(0,
		id3v23TextFrame("TIT2", "v2 Title"),
		id3v23TextFrame("TALB", "Shared Album"),
		id3v23TextFrame("TYER", ""),     // empty year -> missing
		id3v23TextFrame("TRCK", "0/12"), // track 0 -> missing, total kept
		id3v23TextFrame("TCON", "Pop"),  // conflicts with v1 genre (Rock)
	)
	v1 := id3v1Tag("v1 Title", "v1 Artist", "Shared Album", "2001", "v1 Comment", 3, 17)
	file := append(append(append([]byte{}, v2...), audioPadding...), v1...)

	m, err := ReadMergedID3Tags(bytes.NewReader(file))
	if err != nil {
		t.Fatalf("ReadMergedID3Tags returned unexpected error: %v", err)
	}

	if !m.HasID3v1() || m.ID3v1() == nil {
		t.Fatal("expected trailing ID3v1 tag to be detected")
	}
	if m.ID3v2() == nil {
		t.Fatal("expected non-nil ID3v2 metadata")
	}
	if m.Format() != ID3v2_3 || m.FileType() != MP3 {
		t.Errorf("got Format=%v FileType=%v, expected ID3v2.3/MP3", m.Format(), m.FileType())
	}

	// v2 wins the conflicting title.
	if m.Title() != "v2 Title" {
		t.Errorf("Title = %q, expected %q", m.Title(), "v2 Title")
	}
	if s := m.Source(FieldTitle); s != TagSourceV2 {
		t.Errorf("Source(title) = %v, expected TagSourceV2", s)
	}

	// Missing v2 artist is filled from v1.
	if m.Artist() != "v1 Artist" {
		t.Errorf("Artist = %q, expected %q", m.Artist(), "v1 Artist")
	}
	if s := m.Source(FieldArtist); s != TagSourceV1 {
		t.Errorf("Source(artist) = %v, expected TagSourceV1", s)
	}

	// Identical values come from both and are not conflicts.
	if m.Album() != "Shared Album" {
		t.Errorf("Album = %q, expected %q", m.Album(), "Shared Album")
	}
	if s := m.Source(FieldAlbum); s != TagSourceBoth {
		t.Errorf("Source(album) = %v, expected TagSourceBoth", s)
	}

	// Empty v2 year falls back to v1.
	if m.Year() != 2001 {
		t.Errorf("Year = %d, expected 2001", m.Year())
	}
	if s := m.Source(FieldYear); s != TagSourceV1 {
		t.Errorf("Source(year) = %v, expected TagSourceV1", s)
	}

	// Missing v2 track number falls back to v1; v2 track-total is retained.
	if x, n := m.Track(); x != 3 || n != 12 {
		t.Errorf("Track = (%d, %d), expected (3, 12)", x, n)
	}
	if s := m.Source(FieldTrack); s != TagSourceV1 {
		t.Errorf("Source(track) = %v, expected TagSourceV1", s)
	}

	// Genre conflict: v2 wins, conflict recorded.
	if m.Genre() != "Pop" {
		t.Errorf("Genre = %q, expected %q", m.Genre(), "Pop")
	}
	if s := m.Source(FieldGenre); s != TagSourceV2 {
		t.Errorf("Source(genre) = %v, expected TagSourceV2", s)
	}

	// v2 has no comment frame: v1 fills it.
	if m.Comment() != "v1 Comment" {
		t.Errorf("Comment = %q, expected %q", m.Comment(), "v1 Comment")
	}
	if s := m.Source(FieldComment); s != TagSourceV1 {
		t.Errorf("Source(comment) = %v, expected TagSourceV1", s)
	}

	wantConflicts := []string{FieldGenre, FieldTitle}
	if got := m.Conflicts(); !reflect.DeepEqual(got, wantConflicts) {
		t.Errorf("Conflicts = %v, expected %v", got, wantConflicts)
	}

	if s := m.Source("not-a-field"); s != TagSourceNone {
		t.Errorf("Source(unknown) = %v, expected TagSourceNone", s)
	}
	if got := TagSourceNone.String(); got != "none" {
		t.Errorf("TagSourceNone.String() = %q, expected %q", got, "none")
	}

	// Raw exposes the merged, canonically-keyed values.
	raw := m.Raw()
	if raw[FieldArtist] != "v1 Artist" || raw[FieldTitle] != "v2 Title" {
		t.Errorf("Raw() = %v, expected merged artist/title", raw)
	}

	// Legacy ReadFrom behaviour must be unchanged: v2 only, empty artist.
	legacy, err := ReadFrom(bytes.NewReader(file))
	if err != nil {
		t.Fatalf("ReadFrom returned unexpected error: %v", err)
	}
	if legacy.Title() != "v2 Title" || legacy.Artist() != "" {
		t.Errorf("ReadFrom changed behaviour: Title=%q Artist=%q", legacy.Title(), legacy.Artist())
	}
	if legacy.Year() != 0 {
		t.Errorf("ReadFrom Year = %d, expected 0 (empty v2 frame only)", legacy.Year())
	}
}

// TestReadMergedID3TagsV2Only checks that a missing v1 tag is not an error.
func TestReadMergedID3TagsV2Only(t *testing.T) {
	v2 := id3v23Tag(0,
		id3v23TextFrame("TIT2", "Only v2 Title"),
		id3v23TextFrame("TPE1", "Only v2 Artist"),
		id3v23TextFrame("TRCK", "0/12"),
	)
	file := append(v2, audioPadding...) // no trailing TAG

	m, err := ReadMergedID3Tags(bytes.NewReader(file))
	if err != nil {
		t.Fatalf("ReadMergedID3Tags returned unexpected error: %v", err)
	}
	if m.HasID3v1() || m.ID3v1() != nil {
		t.Fatal("expected no ID3v1 tag")
	}
	if m.Title() != "Only v2 Title" || m.Artist() != "Only v2 Artist" {
		t.Errorf("got Title=%q Artist=%q", m.Title(), m.Artist())
	}
	if s := m.Source(FieldArtist); s != TagSourceV2 {
		t.Errorf("Source(artist) = %v, expected TagSourceV2", s)
	}
	if s := m.Source(FieldYear); s != TagSourceNone || m.Year() != 0 {
		t.Errorf("missing year: source=%v year=%d, expected none/0", s, m.Year())
	}
	if x, n := m.Track(); x != 0 || n != 12 {
		t.Errorf("Track = (%d, %d), expected (0, 12)", x, n)
	}
	if c := m.Conflicts(); c == nil || len(c) != 0 {
		t.Errorf("Conflicts = %v, expected empty non-nil slice", c)
	}
}

// TestReadMergedID3TagsV1Only rejects files without an ID3v2 header.
func TestReadMergedID3TagsV1Only(t *testing.T) {
	file := append(audioPadding, id3v1Tag("t", "a", "al", "1999", "c", 1, 0)...)
	_, err := ReadMergedID3Tags(bytes.NewReader(file))
	if err != ErrNotID3v2 {
		t.Fatalf("err = %v, expected ErrNotID3v2", err)
	}
}

// TestReadMergedID3TagsCorruptV2Header ensures a bad v2 version is reported
// even when a valid trailing v1 tag could otherwise mask the problem.
func TestReadMergedID3TagsCorruptV2Header(t *testing.T) {
	badHeader := []byte{'I', 'D', '3', 5, 0, 0, 0, 0, 0, 0} // version 5
	file := append(append(append([]byte{}, badHeader...), audioPadding...),
		id3v1Tag("t", "a", "al", "1999", "c", 1, 0)...)

	_, err := ReadMergedID3Tags(bytes.NewReader(file))
	if err == nil {
		t.Fatal("expected error for unsupported ID3v2 version, got nil")
	}
	if !strings.Contains(err.Error(), "ID3 version") {
		t.Fatalf("err = %v, expected an ID3 version error", err)
	}
}

// TestReadMergedID3TagsTruncatedV2 ensures a truncated v2 frame body is an
// error rather than a silent fallback to the trailing v1 tag.
func TestReadMergedID3TagsTruncatedV2(t *testing.T) {
	// Header claims 1000 bytes of frames; the single frame claims 500 bytes
	// but only 10 follow, so reading must hit a real EOF.
	truncated := id3v23Tag(1000)
	frameHeader := []byte{'T', 'I', 'T', '2', 0, 0, 0x01, 0xF4, 0, 0} // size 500
	truncated = append(truncated, frameHeader...)
	truncated = append(truncated, []byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10}...)

	file := append(append(append([]byte{}, truncated...), audioPadding...),
		id3v1Tag("t", "a", "al", "1999", "c", 1, 0)...)

	_, err := ReadMergedID3Tags(bytes.NewReader(file))
	if err == nil {
		t.Fatal("expected error for truncated ID3v2 frame, got nil")
	}
	if err != io.ErrUnexpectedEOF && !strings.Contains(err.Error(), "EOF") {
		t.Fatalf("err = %v, expected an EOF/truncation error", err)
	}
}

// TestReadMergedID3TagsNumericEdges covers unparsable v2 numbers (treated as
// missing and filled from v1) and genuine numeric conflicts (v2 wins).
func TestReadMergedID3TagsNumericEdges(t *testing.T) {
	v2 := id3v23Tag(0,
		id3v23TextFrame("TYER", "2020"), // conflicts with v1 year
		id3v23TextFrame("TRCK", "xyz"),  // unparsable -> missing
	)
	v1 := id3v1Tag("t", "a", "al", "1999", "c", 7, 0)
	file := append(append(append([]byte{}, v2...), audioPadding...), v1...)

	m, err := ReadMergedID3Tags(bytes.NewReader(file))
	if err != nil {
		t.Fatalf("ReadMergedID3Tags returned unexpected error: %v", err)
	}

	if m.Year() != 2020 {
		t.Errorf("Year = %d, expected 2020 (v2 wins conflict)", m.Year())
	}
	if s := m.Source(FieldYear); s != TagSourceV2 {
		t.Errorf("Source(year) = %v, expected TagSourceV2", s)
	}
	if x, _ := m.Track(); x != 7 {
		t.Errorf("Track number = %d, expected 7 (unparsable v2 filled from v1)", x)
	}
	if s := m.Source(FieldTrack); s != TagSourceV1 {
		t.Errorf("Source(track) = %v, expected TagSourceV1", s)
	}
	if got := m.Conflicts(); !reflect.DeepEqual(got, []string{FieldYear}) {
		t.Errorf("Conflicts = %v, expected [year]", got)
	}
}
