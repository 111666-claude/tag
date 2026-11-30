// Copyright 2015, David Howden
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package tag

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"strings"
)

// ErrNoCueSheet is returned by ReadFLACCueSheet when the FLAC stream does not
// contain a CUESHEET metadata block.
var ErrNoCueSheet = errors.New("no FLAC CUESHEET metadata block")

// CueSheetProvider is implemented by metadata implementations which expose a
// FLAC CUESHEET metadata block. It is currently implemented by FLAC metadata
// (see ReadFLACTags). The CUESHEET block is specific to FLAC, so this is a
// separate (optional) interface rather than part of Metadata.
type CueSheetProvider interface {
	// CueSheet returns the file's cue sheet, or nil if the stream does not
	// contain a CUESHEET metadata block.
	CueSheet() *CueSheet
}

// CueSheet describes the contents of a FLAC CUESHEET metadata block: a track
// and index table for a whole-album audio stream (for example, a live
// recording or a CD image). All sample offsets refer to the FLAC audio stream
// (i.e. they exclude the metadata blocks).
type CueSheet struct {
	// MediaCatalogNumber is the media catalog number (for CD-DA this is
	// normally 13 decimal digits). It is empty if the block does not set one.
	MediaCatalogNumber string

	// LeadInSamples is the number of lead-in samples, which is only
	// meaningful for CD-DA cue sheets.
	LeadInSamples uint64

	// IsCD reports whether the cue sheet describes CD-DA content.
	IsCD bool

	// Tracks contains every track described by the cue sheet, in the order
	// stored in the block. The final track is always the lead-out track and
	// has IsLeadOut set; it marks the end of the audio stream.
	Tracks []CueSheetTrack
}

// CueSheetTrack describes a single track in a CueSheet.
type CueSheetTrack struct {
	// Offset is the track's starting sample, relative to the start of the
	// FLAC audio stream.
	Offset uint64

	// Number is the track number. The lead-out track has the special number
	// 170 for CD-DA cue sheets and 255 otherwise.
	Number int

	// ISRC is the track's ISRC (12 characters), or empty if not set.
	ISRC string

	// NonAudio reports whether the track contains non-audio data.
	NonAudio bool

	// PreEmphasis reports whether the track uses pre-emphasis.
	PreEmphasis bool

	// IsLeadOut reports whether this is the lead-out track (always the last
	// track). The lead-out track has no index points.
	IsLeadOut bool

	// Indexes contains the track's index points in the order stored in the
	// block. It is empty for the lead-out track and for tracks which do not
	// declare any index points.
	Indexes []CueSheetIndex
}

// CueSheetIndex describes an index point within a CueSheetTrack.
type CueSheetIndex struct {
	// Number is the index point number (0 is the pre-gap for CD-DA).
	Number int

	// Offset is the index point's sample offset relative to the start of the
	// track (i.e. relative to CueSheetTrack.Offset).
	Offset uint64

	// AbsoluteOffset is Offset relative to the start of the FLAC audio stream
	// (CueSheetTrack.Offset + Offset).
	AbsoluteOffset uint64
}

// ReadFLACCueSheet reads the FLAC CUESHEET metadata block from the
// io.ReadSeeker. It returns ErrNoCueSheet if the stream has no CUESHEET
// block, and an error describing the location of any malformed data.
func ReadFLACCueSheet(r io.ReadSeeker) (*CueSheet, error) {
	flac, err := readString(r, 4)
	if err != nil {
		return nil, err
	}
	if flac != "fLaC" {
		return nil, errors.New("expected 'fLaC'")
	}

	for {
		last, bt, blockLen, err := readFLACBlockHeader(r)
		if err != nil {
			return nil, err
		}

		if bt == cueSheetBlock {
			return readCueSheetBlock(r, blockLen)
		}

		if _, err := r.Seek(int64(blockLen), io.SeekCurrent); err != nil {
			return nil, fmt.Errorf("flac: could not skip metadata block type %d: %v", bt, err)
		}
		if last {
			return nil, ErrNoCueSheet
		}
	}
}

// readCueSheetBlock reads and parses a CUESHEET block body of the given
// declared length. Parsing is bounded by blockLen so that it can never read
// past the end of the block.
func readCueSheetBlock(r io.Reader, blockLen int) (*CueSheet, error) {
	b, err := readFLACBlockBody(r, cueSheetBlock, blockLen)
	if err != nil {
		return nil, err
	}
	return parseCueSheet(b)
}

// cueSheetParser reads fields from a CUESHEET block body while enforcing the
// block's declared length. Offsets in errors are relative to the start of the
// block body.
type cueSheetParser struct {
	b   []byte
	off int
}

// take returns the next n bytes, or a located error if the block is truncated.
func (p *cueSheetParser) take(n int, what string) ([]byte, error) {
	if n < 0 || p.off > len(p.b)-n {
		return nil, fmt.Errorf("flac: cuesheet: truncated %s at block offset %d: need %d bytes, have %d",
			what, p.off, n, len(p.b)-p.off)
	}
	b := p.b[p.off : p.off+n]
	p.off += n
	return b, nil
}

func (p *cueSheetParser) u8(what string) (byte, error) {
	b, err := p.take(1, what)
	if err != nil {
		return 0, err
	}
	return b[0], nil
}

func (p *cueSheetParser) u64(what string) (uint64, error) {
	b, err := p.take(8, what)
	if err != nil {
		return 0, err
	}
	return binary.BigEndian.Uint64(b), nil
}

// reserved consumes n bytes that the format requires to be zero and reports
// the offset of the first non-zero byte.
func (p *cueSheetParser) reserved(n int, what string) error {
	start := p.off
	b, err := p.take(n, what)
	if err != nil {
		return err
	}
	for i, v := range b {
		if v != 0 {
			return fmt.Errorf("flac: cuesheet: invalid %s: non-zero reserved byte 0x%02x at block offset %d",
				what, v, start+i)
		}
	}
	return nil
}

func trimNUL(s []byte) string {
	return strings.TrimRight(string(s), "\x00")
}

// parseCueSheet parses a CUESHEET metadata block body. b must contain exactly
// the block's declared bytes; the parser checks that every field fits and that
// the declared track/index counts agree with the block length.
func parseCueSheet(b []byte) (*CueSheet, error) {
	p := &cueSheetParser{b: b}

	catalog, err := p.take(128, "media catalog number")
	if err != nil {
		return nil, err
	}
	leadIn, err := p.u64("lead-in sample count")
	if err != nil {
		return nil, err
	}
	flags, err := p.u8("CD-DA flag")
	if err != nil {
		return nil, err
	}
	if flags&0x7f != 0 {
		return nil, fmt.Errorf("flac: cuesheet: invalid header flags: reserved bits set (0x%02x) at block offset %d", flags, p.off-1)
	}
	if err := p.reserved(258, "header reserved bytes"); err != nil {
		return nil, err
	}

	trackCount, err := p.u8("track count")
	if err != nil {
		return nil, err
	}
	if trackCount == 0 {
		return nil, fmt.Errorf("flac: cuesheet: invalid track count 0 at block offset %d: at least one (lead-out) track is required", p.off-1)
	}

	cs := &CueSheet{
		MediaCatalogNumber: trimNUL(catalog),
		LeadInSamples:      leadIn,
		IsCD:               flags&0x80 != 0,
		Tracks:             make([]CueSheetTrack, 0, trackCount),
	}

	if cs.IsCD && trackCount > 100 {
		return nil, fmt.Errorf("flac: cuesheet: invalid track count %d for CD-DA at block offset %d: at most 100 allowed", trackCount, p.off-1)
	}
	// Each track structure is 36 bytes before its index points. Catch a
	// count which cannot possibly fit before starting to read tracks.
	if need := int(trackCount) * 36; len(b)-p.off < need {
		return nil, fmt.Errorf("flac: cuesheet: invalid track count %d at block offset %d: %d bytes required, only %d remain",
			trackCount, p.off-1, need, len(b)-p.off)
	}

	for i := 0; i < int(trackCount); i++ {
		track, err := parseCueSheetTrack(p, cs.IsCD, i+1)
		if err != nil {
			return nil, err
		}
		cs.Tracks = append(cs.Tracks, track)
	}

	// The final track is always the lead-out track.
	leadOut := &cs.Tracks[len(cs.Tracks)-1]
	leadOut.IsLeadOut = true
	expectedLeadOut := 255
	if cs.IsCD {
		expectedLeadOut = 170
	}
	if leadOut.Number != expectedLeadOut {
		return nil, fmt.Errorf("flac: cuesheet: invalid lead-out track number %d: expected %d", leadOut.Number, expectedLeadOut)
	}
	if len(leadOut.Indexes) != 0 {
		return nil, fmt.Errorf("flac: cuesheet: lead-out track %d must not have index points (found %d)", leadOut.Number, len(leadOut.Indexes))
	}

	if p.off != len(b) {
		return nil, fmt.Errorf("flac: cuesheet: %d trailing bytes after final track at block offset %d (block declares %d bytes)",
			len(b)-p.off, p.off, len(b))
	}

	return cs, nil
}

func parseCueSheetTrack(p *cueSheetParser, isCD bool, ordinal int) (CueSheetTrack, error) {
	var t CueSheetTrack
	name := fmt.Sprintf("track %d", ordinal)

	offset, err := p.u64(name + " offset")
	if err != nil {
		return t, err
	}
	number, err := p.u8(name + " number")
	if err != nil {
		return t, err
	}
	isrc, err := p.take(12, name+" ISRC")
	if err != nil {
		return t, err
	}
	flags, err := p.u8(name + " flags")
	if err != nil {
		return t, err
	}
	if flags&0x3f != 0 {
		return t, fmt.Errorf("flac: cuesheet: invalid %s: reserved flag bits set (0x%02x) at block offset %d", name, flags, p.off-1)
	}
	if err := p.reserved(13, name+" reserved bytes"); err != nil {
		return t, err
	}
	indexCount, err := p.u8(name + " index count")
	if err != nil {
		return t, err
	}

	if number == 0 {
		return t, fmt.Errorf("flac: cuesheet: invalid %s number 0 at block offset %d: track numbers must be non-zero", name, p.off-1)
	}
	if isCD && indexCount > 100 {
		return t, fmt.Errorf("flac: cuesheet: invalid %s index count %d at block offset %d: at most 100 allowed for CD-DA",
			name, indexCount, p.off-1)
	}
	// Each index point is 12 bytes. Catch a count which cannot fit before
	// attempting to read the index structures.
	if need := int(indexCount) * 12; len(p.b)-p.off < need {
		return t, fmt.Errorf("flac: cuesheet: invalid %s index count %d at block offset %d: %d bytes required, only %d remain",
			name, indexCount, p.off-1, need, len(p.b)-p.off)
	}

	t = CueSheetTrack{
		Offset:      offset,
		Number:      int(number),
		ISRC:        trimNUL(isrc),
		NonAudio:    flags&0x80 != 0,
		PreEmphasis: flags&0x40 != 0,
		Indexes:     make([]CueSheetIndex, 0, indexCount),
	}

	for j := 0; j < int(indexCount); j++ {
		indexName := fmt.Sprintf("%s index %d", name, j+1)
		indexOffset, err := p.u64(indexName + " offset")
		if err != nil {
			return t, err
		}
		indexNumber, err := p.u8(indexName + " number")
		if err != nil {
			return t, err
		}
		if err := p.reserved(3, indexName+" reserved bytes"); err != nil {
			return t, err
		}
		absolute := offset + indexOffset
		if absolute < offset {
			return t, fmt.Errorf("flac: cuesheet: %s absolute sample offset overflows uint64 (track offset %d + index offset %d)",
				indexName, offset, indexOffset)
		}
		t.Indexes = append(t.Indexes, CueSheetIndex{
			Number:         int(indexNumber),
			Offset:         indexOffset,
			AbsoluteOffset: absolute,
		})
	}

	return t, nil
}
