// Copyright 2026, David Howden
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package tag

import (
	"errors"
	"fmt"
	"io"
	"sort"
)

// ErrNotID3v2 is returned by ReadMergedID3Tags when the input does not start
// with an ID3v2 tag.  A file which only carries an ID3v1 tag is not accepted
// by the merged reader: use ReadID3v1Tags (or ReadFrom) for v1-only files.
var ErrNotID3v2 = errors.New("invalid ID3v2 header")

// TagSource identifies which tag version supplied the value of a merged
// metadata field.
type TagSource int

const (
	// TagSourceNone means the field is absent (or empty) in both tag versions.
	TagSourceNone TagSource = iota
	// TagSourceV1 means the value was taken from the ID3v1 tag because the
	// ID3v2 tag did not carry a usable value.
	TagSourceV1
	// TagSourceV2 means the value was taken from the ID3v2 tag, either because
	// the ID3v1 tag had no value for the field or because the values conflicted
	// (in the latter case the field is also reported by Conflicts).
	TagSourceV2
	// TagSourceBoth means both tags carried the same usable value.
	TagSourceBoth
)

func (s TagSource) String() string {
	switch s {
	case TagSourceV1:
		return "ID3v1"
	case TagSourceV2:
		return "ID3v2"
	case TagSourceBoth:
		return "ID3v1+ID3v2"
	}
	return "none"
}

// Canonical field names accepted by MergedID3Metadata.Source.  These describe
// the fields that exist in both tag versions and are therefore eligible for
// merging.
const (
	FieldTitle   = "title"
	FieldArtist  = "artist"
	FieldAlbum   = "album"
	FieldYear    = "year"
	FieldTrack   = "track"
	FieldGenre   = "genre"
	FieldComment = "comment"
)

// MergedID3Metadata is the Metadata implementation returned by
// ReadMergedID3Tags.  It combines an ID3v2 tag with the trailing ID3v1 tag of
// the same MP3 file.
//
// Merge rules, applied per field:
//   - A non-empty ID3v2 value always wins.
//   - An empty string, or a zero year/track number, is treated as missing, so
//     the ID3v1 value (if any) fills the gap.
//   - When both tags carry a usable value and they differ, the ID3v2 value is
//     used and the field is recorded as a conflict (see Conflicts and Source).
//     Conflicts are data, not errors: the read still succeeds.
//   - Fields that only exist in ID3v2 (album artist, composer, disc, lyrics,
//     picture) are passed through unchanged.
type MergedID3Metadata struct {
	v1 Metadata // nil when the file has no trailing ID3v1 tag
	v2 Metadata

	sources   map[string]TagSource
	conflicts []string

	title       string
	artist      string
	album       string
	albumArtist string
	composer    string
	genre       string
	comment     string
	lyrics      string
	year        int
	track       int
	trackTotal  int
	disc        int
	discTotal   int
	picture     *Picture
}

// ReadMergedID3Tags reads an MP3 file that starts with an ID3v2 tag and
// merges it with the trailing ID3v1 tag (if present).
//
// Behaviour:
//   - ErrNotID3v2 is returned when the input does not begin with an ID3v2
//     header.
//   - Any error parsing the ID3v2 tag (unknown version, truncated frame, ...)
//     is returned as-is.  A corrupted ID3v2 tag never falls back to ID3v1, so
//     a broken tag can never be silently reported as a successful read.
//   - A missing ID3v1 tag is not an error: the returned metadata simply has no
//     v1 source (see HasID3v1 and ID3v1).
//
// ReadFrom is unaffected and keeps its original v2-only behaviour.
func ReadMergedID3Tags(r io.ReadSeeker) (*MergedID3Metadata, error) {
	b, err := readBytes(r, 3)
	if err != nil {
		return nil, err
	}
	if _, err := r.Seek(-3, io.SeekCurrent); err != nil {
		return nil, fmt.Errorf("could not seek back to original position: %v", err)
	}
	if string(b) != "ID3" {
		return nil, ErrNotID3v2
	}

	v2, err := ReadID3v2Tags(r)
	if err != nil {
		// Corrupted ID3v2: do not fall back to ID3v1.
		return nil, err
	}

	m := &MergedID3Metadata{
		v2:      v2,
		sources: make(map[string]TagSource),
	}

	// A trailing ID3v1 tag occupies the last 128 bytes, so a shorter file
	// cannot contain one (this also keeps Seek(-128, SeekEnd) within range
	// for small in-memory readers).
	end, err := r.Seek(0, io.SeekEnd)
	if err != nil {
		return nil, fmt.Errorf("could not determine file size: %v", err)
	}
	if end >= 128 {
		v1, err := ReadID3v1Tags(r)
		switch {
		case err == nil:
			m.v1 = v1
		case err == ErrNotID3v1:
			// No trailing ID3v1 tag: v1 stays nil, this is not an error.
		default:
			return nil, err
		}
	}

	m.merge()
	return m, nil
}

// mergeText merges two string field values.  Empty strings count as missing.
func mergeText(v2, v1 string) (value string, source TagSource, conflict bool) {
	switch {
	case v2 != "":
		if v1 != "" {
			if v1 == v2 {
				return v2, TagSourceBoth, false
			}
			return v2, TagSourceV2, true
		}
		return v2, TagSourceV2, false
	case v1 != "":
		return v1, TagSourceV1, false
	default:
		return "", TagSourceNone, false
	}
}

// mergeNumber merges two numeric field values (year, track number).  Zero
// counts as missing.
func mergeNumber(v2, v1 int) (value int, source TagSource, conflict bool) {
	switch {
	case v2 != 0:
		if v1 != 0 {
			if v1 == v2 {
				return v2, TagSourceBoth, false
			}
			return v2, TagSourceV2, true
		}
		return v2, TagSourceV2, false
	case v1 != 0:
		return v1, TagSourceV1, false
	default:
		return 0, TagSourceNone, false
	}
}

func (m *MergedID3Metadata) merge() {
	var v1Title, v1Artist, v1Album, v1Genre, v1Comment string
	var v1Year, v1Track int
	if m.v1 != nil {
		v1Title = m.v1.Title()
		v1Artist = m.v1.Artist()
		v1Album = m.v1.Album()
		v1Genre = m.v1.Genre()
		v1Comment = m.v1.Comment()
		v1Year = m.v1.Year()
		v1Track, _ = m.v1.Track()
	}

	v2Track, v2TrackTotal := m.v2.Track()

	mergeTextField := func(field, v2, v1 string, set func(string)) {
		value, source, conflict := mergeText(v2, v1)
		m.sources[field] = source
		if conflict {
			m.conflicts = append(m.conflicts, field)
		}
		set(value)
	}
	mergeNumberField := func(field string, v2, v1 int, set func(int)) {
		value, source, conflict := mergeNumber(v2, v1)
		m.sources[field] = source
		if conflict {
			m.conflicts = append(m.conflicts, field)
		}
		set(value)
	}

	mergeTextField(FieldTitle, m.v2.Title(), v1Title, func(v string) { m.title = v })
	mergeTextField(FieldArtist, m.v2.Artist(), v1Artist, func(v string) { m.artist = v })
	mergeTextField(FieldAlbum, m.v2.Album(), v1Album, func(v string) { m.album = v })
	mergeTextField(FieldGenre, m.v2.Genre(), v1Genre, func(v string) { m.genre = v })
	mergeTextField(FieldComment, m.v2.Comment(), v1Comment, func(v string) { m.comment = v })
	mergeNumberField(FieldYear, m.v2.Year(), v1Year, func(v int) { m.year = v })
	mergeNumberField(FieldTrack, v2Track, v1Track, func(v int) { m.track = v })
	// ID3v1 has no track-total field, the total always comes from ID3v2.
	m.trackTotal = v2TrackTotal

	// ID3v2-only fields.
	m.albumArtist = m.v2.AlbumArtist()
	m.composer = m.v2.Composer()
	m.lyrics = m.v2.Lyrics()
	m.disc, m.discTotal = m.v2.Disc()
	m.picture = m.v2.Picture()

	sort.Strings(m.conflicts)
}

// Source reports which tag version supplied the merged value for the given
// canonical field name (see the Field* constants).  Unknown field names and
// fields missing from both tags return TagSourceNone.
func (m *MergedID3Metadata) Source(field string) TagSource {
	return m.sources[field]
}

// Conflicts returns the sorted canonical names of fields for which both tags
// carried different usable values.  It returns an empty (non-nil) slice when
// there are no conflicts.
func (m *MergedID3Metadata) Conflicts() []string {
	out := make([]string, len(m.conflicts))
	copy(out, m.conflicts)
	return out
}

// HasID3v1 reports whether a trailing ID3v1 tag was found.
func (m *MergedID3Metadata) HasID3v1() bool {
	return m.v1 != nil
}

// ID3v1 returns the parsed trailing ID3v1 tag, or nil when the file has none.
func (m *MergedID3Metadata) ID3v1() Metadata {
	return m.v1
}

// ID3v2 returns the parsed ID3v2 tag.
func (m *MergedID3Metadata) ID3v2() Metadata {
	return m.v2
}

// Format returns the ID3v2 version, which determines the merged tag format.
func (m *MergedID3Metadata) Format() Format { return m.v2.Format() }

// FileType always returns MP3 for merged ID3 tags.
func (m *MergedID3Metadata) FileType() FileType { return MP3 }

func (m *MergedID3Metadata) Title() string       { return m.title }
func (m *MergedID3Metadata) Album() string       { return m.album }
func (m *MergedID3Metadata) Artist() string      { return m.artist }
func (m *MergedID3Metadata) AlbumArtist() string { return m.albumArtist }
func (m *MergedID3Metadata) Composer() string    { return m.composer }
func (m *MergedID3Metadata) Genre() string       { return m.genre }
func (m *MergedID3Metadata) Year() int           { return m.year }
func (m *MergedID3Metadata) Lyrics() string      { return m.lyrics }
func (m *MergedID3Metadata) Comment() string     { return m.comment }
func (m *MergedID3Metadata) Picture() *Picture   { return m.picture }

func (m *MergedID3Metadata) Track() (int, int) { return m.track, m.trackTotal }
func (m *MergedID3Metadata) Disc() (int, int)  { return m.disc, m.discTotal }

// Raw returns the merged values keyed by canonical field names.  Unlike the
// underlying tags, keys are stable across ID3 versions.
func (m *MergedID3Metadata) Raw() map[string]interface{} {
	return map[string]interface{}{
		FieldTitle:     m.title,
		FieldArtist:    m.artist,
		FieldAlbum:     m.album,
		"album_artist": m.albumArtist,
		"composer":     m.composer,
		FieldYear:      m.year,
		FieldTrack:     m.track,
		"track_total":  m.trackTotal,
		"disc":         m.disc,
		"disc_total":   m.discTotal,
		FieldGenre:     m.genre,
		FieldComment:   m.comment,
		"lyrics":       m.lyrics,
		"picture":      m.picture,
	}
}
