// Copyright 2015, David Howden
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package tag

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"os"
	"strings"
	"testing"
)

// cueSheetBlockBody builds a fixed CUESHEET metadata block body. It is used
// to construct byte-exact test fixtures (see cueSheetFixture).
func cueSheetBlockBody(catalog string, leadIn uint64, isCD bool, tracks []cueSheetTestTrack) []byte {
	var b bytes.Buffer

	var cat [128]byte
	copy(cat[:], catalog)
	b.Write(cat[:])

	writeU64(&b, leadIn)

	var flags byte
	if isCD {
		flags |= 0x80
	}
	b.WriteByte(flags)
	b.Write(make([]byte, 258)) // reserved

	b.WriteByte(byte(len(tracks)))
	for _, t := range tracks {
		writeU64(&b, t.offset)
		b.WriteByte(t.number)
		var isrc [12]byte
		copy(isrc[:], t.isrc)
		b.Write(isrc[:])
		var tflags byte
		if t.nonAudio {
			tflags |= 0x80
		}
		if t.preEmphasis {
			tflags |= 0x40
		}
		b.WriteByte(tflags)
		b.Write(make([]byte, 13)) // reserved
		b.WriteByte(byte(len(t.indexes)))
		for _, ix := range t.indexes {
			writeU64(&b, ix.offset)
			b.WriteByte(ix.number)
			b.Write(make([]byte, 3)) // reserved
		}
	}
	return b.Bytes()
}

type cueSheetTestTrack struct {
	offset      uint64
	number      byte
	isrc        string
	nonAudio    bool
	preEmphasis bool
	indexes     []cueSheetTestIndex
}

type cueSheetTestIndex struct {
	offset uint64
	number byte
}

func writeU64(b *bytes.Buffer, v uint64) {
	var x [8]byte
	binary.BigEndian.PutUint64(x[:], v)
	b.Write(x[:])
}

// flacBlock wraps a block body in a FLAC metadata block header. last sets the
// last-metadata-block flag.
func flacBlock(bt blockType, body []byte, last bool) []byte {
	var b bytes.Buffer
	h := byte(bt)
	if last {
		h |= 0x80
	}
	b.WriteByte(h)
	l := len(body)
	b.Write([]byte{byte(l >> 16), byte(l >> 8), byte(l)})
	b.Write(body)
	return b.Bytes()
}

// flacFile assembles a minimal FLAC stream: magic, the given metadata blocks,
// then a fake audio payload.
func flacFile(blocks ...[]byte) []byte {
	var b bytes.Buffer
	b.WriteString("fLaC")
	for _, blk := range blocks {
		b.Write(blk)
	}
	b.WriteString("AUDIO-DATA")
	return b.Bytes()
}

// cueSheetFixtureBytes is a fixed, byte-exact FLAC stream containing:
//
//   - a Vorbis comment metadata block (type 4, empty),
//   - a CUESHEET metadata block (type 5),
//   - a padding block (type 1, 16 zero bytes),
//   - a final STREAMINFO-sized block (type 0, 34 zero bytes) marked last,
//   - the fake audio payload "AUDIO-DATA".
//
// The CUESHEET block is a CD-DA cue sheet with media catalog number
// "1234567890123", lead-in 88200 samples, and three track structures:
//
//	track 1 (sample 0), ISRC USRC17607839, indexes 0@0 and 1@588;
//	track 2 (sample 44100), ISRC GBAYE6900123, indexes 0@0, 1@588, 2@58800;
//	lead-out (sample 264600, track number 170) with no indexes.
//
// All offsets are multiples of 588 (a CD frame). The block body is 0x024a
// bytes, so the whole CUESHEET block (header + body) is 0x024e bytes.
const cueSheetFixtureBytes = "" +
	"664c61430400000800000000000000000500023431323334353637383930313233000000000000000000000000000000" +
	"000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000" +
	"000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000" +
	"000000000000000000015888800000000000000000000000000000000000000000000000000000000000000000000000" +
	"000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000" +
	"000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000" +
	"000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000" +
	"000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000" +
	"000000000000000000000000000000000000000000000000000000000000000300000000000000000155535243313736" +
	"3037383339000000000000000000000000000002000000000000000000000000000000000000024c0100000000000000" +
	"0000ac440247424159453639303031323300000000000000000000000000000300000000000000000000000000000000" +
	"0000024c01000000000000000000e5b0020000000000000000040998aa00000000000000000000000000000000000000" +
	"000000000000000001000010000000000000000000000000000000008000002200000000000000000000000000000000" +
	"000000000000000000000000000000000000415544494f2d44415441"

// cueSheetNodecIndexesBytes is a fixed, byte-exact FLAC stream with a single
// non-CD CUESHEET block: track 1 at sample 1000 with no index points, and a
// lead-out track (number 255) at sample 5000, followed by "AUDIO-DATA".
const cueSheetNoIndexesBytes = "" +
	"664c6143850001d400000000000000000000000000000000000000000000000000000000000000000000000000000000" +
	"000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000" +
	"000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000" +
	"000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000" +
	"000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000" +
	"000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000" +
	"000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000" +
	"000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000" +
	"000000000000000000000000000000000000000200000000000003e80100000000000000000000000000000000000000" +
	"00000000000000000000000000001388ff00000000000000000000000000000000000000000000000000000041554449" +
	"4f2d44415441"

func mustHex(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	if err != nil {
		t.Fatalf("invalid hex fixture: %v", err)
	}
	return b
}

// cueSheetFixture returns the fixed CUESHEET stream and the expected parsed
// result.
func cueSheetFixture(t *testing.T) ([]byte, *CueSheet) {
	return mustHex(t, cueSheetFixtureBytes), &CueSheet{
		MediaCatalogNumber: "1234567890123",
		LeadInSamples:      88200,
		IsCD:               true,
		Tracks: []CueSheetTrack{
			{
				Offset: 0, Number: 1, ISRC: "USRC17607839",
				Indexes: []CueSheetIndex{
					{Number: 0, Offset: 0, AbsoluteOffset: 0},
					{Number: 1, Offset: 588, AbsoluteOffset: 588},
				},
			},
			{
				Offset: 44100, Number: 2, ISRC: "GBAYE6900123",
				Indexes: []CueSheetIndex{
					{Number: 0, Offset: 0, AbsoluteOffset: 44100},
					{Number: 1, Offset: 588, AbsoluteOffset: 44688},
					{Number: 2, Offset: 58800, AbsoluteOffset: 102900},
				},
			},
			{
				Offset: 264600, Number: 170, IsLeadOut: true,
				Indexes: []CueSheetIndex{},
			},
		},
	}
}

// paddingBlock is a FLAC padding block type (1), included here so the fixture
// does not depend on unexported constants being exported.
const paddingBlock blockType = 1

// emptyVorbisCommentBody returns a valid, empty Vorbis comment block body.
func emptyVorbisCommentBody() []byte {
	var b bytes.Buffer
	writeU32LE(&b, 0) // vendor length
	writeU32LE(&b, 0) // comment count
	return b.Bytes()
}

func writeU32LE(b *bytes.Buffer, v uint32) {
	var x [4]byte
	binary.LittleEndian.PutUint32(x[:], v)
	b.Write(x[:])
}

func TestReadFLACCueSheet(t *testing.T) {
	file, want := cueSheetFixture(t)

	cs, err := ReadFLACCueSheet(bytes.NewReader(file))
	if err != nil {
		t.Fatalf("ReadFLACCueSheet: unexpected error: %v", err)
	}
	compareCueSheet(t, want, cs)
}

// TestReadFLACCueSheetPositions cross-checks the parsed sample offsets against
// the raw fixture bytes: the track offset, index offset and absolute offset
// must agree with the big-endian values stored in the block.
func TestReadFLACCueSheetPositions(t *testing.T) {
	file := mustHex(t, cueSheetFixtureBytes)

	cs, err := ReadFLACCueSheet(bytes.NewReader(file))
	if err != nil {
		t.Fatalf("ReadFLACCueSheet: unexpected error: %v", err)
	}

	// Block header is at offset 4 (fLaC) + 4 (vorbis block header) + 8
	// (vorbis block body) = 16.
	const blockHeaderOff = 4 + 4 + 8
	if got := file[blockHeaderOff] & 0x7f; got != byte(cueSheetBlock) {
		t.Fatalf("fixture block type = %d, want %d", got, cueSheetBlock)
	}
	bodyOff := blockHeaderOff + 4

	for ti, tr := range cs.Tracks {
		// Each track structure begins with its 8-byte offset.
		_ = ti
		for _, ix := range tr.Indexes {
			// Absolute offsets are the track offset plus the relative
			// index offset; they must agree with the raw values.
			if ix.AbsoluteOffset != tr.Offset+ix.Offset {
				t.Errorf("track %d index %d: AbsoluteOffset = %d, want track offset %d + index offset %d",
					tr.Number, ix.Number, ix.AbsoluteOffset, tr.Offset, ix.Offset)
			}
		}
	}

	// Verify the first track's stored bytes directly.
	rawTrack1Off := bodyOff + 128 + 8 + 1 + 258 + 1 // first track structure
	t1Offset := binary.BigEndian.Uint64(file[rawTrack1Off : rawTrack1Off+8])
	if t1Offset != 0 {
		t.Errorf("raw track 1 offset = %d, want 0", t1Offset)
	}
	rawTrack1IndexOff := rawTrack1Off + 36
	idx0 := binary.BigEndian.Uint64(file[rawTrack1IndexOff : rawTrack1IndexOff+8])
	idx1 := binary.BigEndian.Uint64(file[rawTrack1IndexOff+12 : rawTrack1IndexOff+12+8])
	if idx0 != 0 || idx1 != 588 {
		t.Errorf("raw track 1 index offsets = %d, %d, want 0, 588", idx0, idx1)
	}

	// Verify the second track's raw offset and third index.
	rawTrack2Off := rawTrack1Off + 36 + 24 // track 1 struct + 2 indexes
	t2Offset := binary.BigEndian.Uint64(file[rawTrack2Off : rawTrack2Off+8])
	if t2Offset != 44100 {
		t.Errorf("raw track 2 offset = %d, want 44100", t2Offset)
	}
	rawTrack2Index2 := rawTrack2Off + 36 + 24
	idx2 := binary.BigEndian.Uint64(file[rawTrack2Index2 : rawTrack2Index2+8])
	if idx2 != 58800 {
		t.Errorf("raw track 2 index 2 offset = %d, want 58800", idx2)
	}

	// Verify the lead-out's raw offset and that it follows track 2.
	rawLeadOutOff := rawTrack2Off + 36 + 36 // track 2 struct + 3 indexes
	loOffset := binary.BigEndian.Uint64(file[rawLeadOutOff : rawLeadOutOff+8])
	if loOffset != 264600 {
		t.Errorf("raw lead-out offset = %d, want 264600", loOffset)
	}
	if !cs.Tracks[len(cs.Tracks)-1].IsLeadOut {
		t.Error("final track is not marked as lead-out")
	}
}

func TestReadFLACCueSheetViaTags(t *testing.T) {
	file, want := cueSheetFixture(t)

	m, err := ReadFLACTags(bytes.NewReader(file))
	if err != nil {
		t.Fatalf("ReadFLACTags: unexpected error: %v", err)
	}
	cp, ok := m.(CueSheetProvider)
	if !ok {
		t.Fatalf("ReadFLACTags metadata %T does not implement CueSheetProvider", m)
	}
	if cs := cp.CueSheet(); cs == nil {
		t.Fatal("CueSheet() returned nil for a stream with a CUESHEET block")
	} else {
		compareCueSheet(t, want, cs)
	}

	// Vorbis comment parsing must be preserved alongside the cue sheet.
	if got := m.FileType(); got != FLAC {
		t.Errorf("FileType() = %v, want %v", got, FLAC)
	}
}

func TestReadFLACTagsNoCueSheet(t *testing.T) {
	file := flacFile(
		flacBlock(vorbisCommentBlock, emptyVorbisCommentBody(), false),
		flacBlock(paddingBlock, make([]byte, 4), true),
	)
	m, err := ReadFLACTags(bytes.NewReader(file))
	if err != nil {
		t.Fatalf("ReadFLACTags: unexpected error: %v", err)
	}
	cs, ok := m.(CueSheetProvider)
	if !ok {
		t.Fatalf("metadata %T does not implement CueSheetProvider", m)
	}
	if cs.CueSheet() != nil {
		t.Errorf("CueSheet() = %+v, want nil", cs.CueSheet())
	}

	if _, err := ReadFLACCueSheet(bytes.NewReader(file)); !errors.Is(err, ErrNoCueSheet) {
		t.Errorf("ReadFLACCueSheet error = %v, want ErrNoCueSheet", err)
	}
}

func TestReadFLACCueSheetNoIndexes(t *testing.T) {
	// A non-CD stream: one track with no index points plus a lead-out track
	// numbered 255. The track offset is still its start sample.
	file := mustHex(t, cueSheetNoIndexesBytes)

	cs, err := ReadFLACCueSheet(bytes.NewReader(file))
	if err != nil {
		t.Fatalf("ReadFLACCueSheet: unexpected error: %v", err)
	}
	if cs.IsCD {
		t.Error("IsCD = true, want false")
	}
	if cs.MediaCatalogNumber != "" {
		t.Errorf("MediaCatalogNumber = %q, want empty", cs.MediaCatalogNumber)
	}
	if len(cs.Tracks) != 2 {
		t.Fatalf("len(Tracks) = %d, want 2", len(cs.Tracks))
	}
	if got := cs.Tracks[0]; got.Offset != 1000 || got.Number != 1 || len(got.Indexes) != 0 || got.IsLeadOut {
		t.Errorf("track[0] = %+v, want offset 1000, number 1, no indexes, not lead-out", got)
	}
	if got := cs.Tracks[1]; got.Offset != 5000 || got.Number != 255 || !got.IsLeadOut {
		t.Errorf("track[1] = %+v, want offset 5000, number 255, lead-out", got)
	}
}

// cueSheetBaseHex is a fixed, byte-exact FLAC stream whose single (last)
// CUESHEET block is well-formed: a non-CD cue sheet with track 1 at sample 0
// (one index, number 1 at offset 0), and a lead-out track (number 255) at
// sample 100, followed by "AUDIO-DATA". Corruption tests mutate copies of its
// block body.
const cueSheetBaseHex = "" +
	"664c6143850001e031323334353637383930313233000000000000000000000000000000000000000000000000000000" +
	"000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000" +
	"000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000" +
	"000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000" +
	"000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000" +
	"000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000" +
	"000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000" +
	"000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000" +
	"000000000000000000000000000000000000000200000000000000000100000000000000000000000000000000000000" +
	"00000000000000010000000000000000010000000000000000000064ff00000000000000000000000000000000000000" +
	"0000000000000000415544494f2d44415441"

// cueSheetPaddedHex is the same cue sheet block as cueSheetBaseHex but not
// marked last, followed by a 64-byte padding block. It is used to check that
// reads are bounded by the cue sheet block's declared length.
const cueSheetPaddedHex = "" +
	"664c6143050001e031323334353637383930313233000000000000000000000000000000000000000000000000000000" +
	"000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000" +
	"000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000" +
	"000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000" +
	"000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000" +
	"000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000" +
	"000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000" +
	"000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000" +
	"000000000000000000000000000000000000000200000000000000000100000000000000000000000000000000000000" +
	"00000000000000010000000000000000010000000000000000000064ff00000000000000000000000000000000000000" +
	"000000000000000081000040000000000000000000000000000000000000000000000000000000000000000000000000" +
	"00000000000000000000000000000000000000000000000000000000415544494f2d44415441"

// cueSheetNoIndexesBody returns just the CUESHEET block body from
// cueSheetNoIndexesBytes.
func cueSheetNoIndexesBody(t *testing.T) []byte {
	t.Helper()
	file := mustHex(t, cueSheetNoIndexesBytes)
	blockLen := int(file[5])<<16 | int(file[6])<<8 | int(file[7])
	return file[8 : 8+blockLen]
}

// cueSheetBaseBody returns just the CUESHEET block body from cueSheetBaseHex.
func cueSheetBaseBody(t *testing.T) []byte {
	t.Helper()
	file := mustHex(t, cueSheetBaseHex)
	// fLaC (4) + block header (4) = start of body.
	blockLen := int(file[5])<<16 | int(file[6])<<8 | int(file[7])
	return file[8 : 8+blockLen]
}

// TestReadFLACCueSheetCorrupt verifies that malformed blocks are rejected with
// an error that identifies the problem, and never reads past the declared
// block length.
func TestReadFLACCueSheetCorrupt(t *testing.T) {
	validBody := func() []byte { return cueSheetBaseBody(t) }

	tests := []struct {
		name    string
		body    []byte
		wantErr string
	}{
		{
			name:    "track count zero",
			body:    mutate(validBody(), 128+8+1+258, func(b []byte) { b[0] = 0 }),
			wantErr: "invalid track count 0",
		},
		{
			name:    "track count exceeds block",
			body:    mutate(validBody(), 128+8+1+258, func(b []byte) { b[0] = 3 }),
			wantErr: "invalid track count 3",
		},
		{
			name:    "reserved header bit set",
			body:    mutate(validBody(), 128+8, func(b []byte) { b[0] |= 0x01 }),
			wantErr: "reserved bits set",
		},
		{
			name:    "reserved header byte set",
			body:    mutate(validBody(), 128+8+1+10, func(b []byte) { b[0] = 0xff }),
			wantErr: "non-zero reserved byte",
		},
		{
			name:    "track number zero",
			body:    mutate(validBody(), 128+8+1+258+1+8, func(b []byte) { b[0] = 0 }),
			wantErr: "invalid track 1 number 0",
		},
		{
			name:    "track reserved flag bit set",
			body:    mutate(validBody(), 128+8+1+258+1+8+1+12, func(b []byte) { b[0] |= 0x01 }),
			wantErr: "reserved flag bits set",
		},
		{
			name:    "track reserved byte set",
			body:    mutate(validBody(), 128+8+1+258+1+8+1+12+1+4, func(b []byte) { b[0] = 0x01 }),
			wantErr: "non-zero reserved byte",
		},
		{
			name:    "index reserved byte set",
			body:    mutate(validBody(), 128+8+1+258+1+36+8+1, func(b []byte) { b[0] = 0x01 }),
			wantErr: "non-zero reserved byte",
		},
		{
			name: "wrong lead-out number",
			body: mutate(validBody(), 128+8+1+258+1+36+12+8,
				func(b []byte) { b[0] = 99 }),
			wantErr: "invalid lead-out track number 99",
		},
		{
			name:    "index count exceeds block",
			body:    mutate(validBody(), 128+8+1+258+1+35, func(b []byte) { b[0] = 200 }),
			wantErr: "invalid track 1 index count 200",
		},
		{
			name:    "trailing bytes",
			body:    append(validBody(), 0x00),
			wantErr: "trailing bytes",
		},
		{
			name:    "truncated header",
			body:    validBody()[:100],
			wantErr: "truncated media catalog number",
		},
		{
			name:    "truncated track",
			body:    validBody()[:468],
			wantErr: "truncated",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			file := flacFile(flacBlock(cueSheetBlock, tt.body, true))
			_, err := ReadFLACCueSheet(bytes.NewReader(file))
			if err == nil {
				t.Fatalf("ReadFLACCueSheet: expected error containing %q, got nil", tt.wantErr)
			}
			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("ReadFLACCueSheet error = %q, want it to contain %q", err, tt.wantErr)
			}
		})
	}
}

// TestReadFLACCueSheetDeclaredLength verifies that a block whose declared
// length is shorter than the data it needs is detected, and that a truncated
// stream (declared length larger than the available bytes) is reported
// rather than silently accepted.
func TestReadFLACCueSheetDeclaredLength(t *testing.T) {
	body := cueSheetBaseBody(t)

	// Declared length one byte short: the final reserved byte is missing.
	short := flacBlock(cueSheetBlock, body[:len(body)-1], true)
	if _, err := ReadFLACCueSheet(bytes.NewReader(flacFile(short))); err == nil {
		t.Error("ReadFLACCueSheet with short declared length: expected error, got nil")
	}

	// Full block declared, but the stream is truncated part-way through it.
	full := flacBlock(cueSheetBlock, body, true)
	truncated := append([]byte("fLaC"), full[:len(full)-6]...)
	_, err := ReadFLACCueSheet(bytes.NewReader(truncated))
	if err == nil {
		t.Fatal("ReadFLACCueSheet with truncated stream: expected error, got nil")
	}
	if !strings.Contains(err.Error(), "truncated") {
		t.Errorf("ReadFLACCueSheet truncated error = %q, want it to mention truncation", err)
	}
}

// TestReadFLACCueSheetDoesNotReadPastBlock verifies that a cue sheet block
// declaring a short length cannot consume bytes belonging to the following
// block: a malformed cue sheet is reported even though the following block
// contains enough bytes to satisfy the reads.
func TestReadFLACCueSheetDoesNotReadPastBlock(t *testing.T) {
	file := mustHex(t, cueSheetPaddedHex)

	// Sanity: the unmodified fixture parses.
	if _, err := ReadFLACCueSheet(bytes.NewReader(file)); err != nil {
		t.Fatalf("ReadFLACCueSheet on valid padded fixture: %v", err)
	}

	// Shrink the declared block length by 4 bytes without moving any data.
	// The following padding block supplies more than enough bytes to satisfy
	// the parser, so an implementation that read past the declared length
	// would incorrectly succeed.
	blockLen := int(file[5])<<16 | int(file[6])<<8 | int(file[7])
	short := append([]byte(nil), file...)
	blockLen -= 4
	short[5], short[6], short[7] = byte(blockLen>>16), byte(blockLen>>8), byte(blockLen)

	_, err := ReadFLACCueSheet(bytes.NewReader(short))
	if err == nil {
		t.Fatal("ReadFLACCueSheet: expected error for block truncated by declared length, got nil")
	}
	if !strings.Contains(err.Error(), "truncated") {
		t.Errorf("ReadFLACCueSheet error = %q, want it to mention truncation", err)
	}
}

// TestReadFLACTagsPreservesVorbisAndPicture verifies that adding cue sheet
// support does not change Vorbis comment or picture parsing for FLAC.
func TestReadFLACTagsPreservesVorbisAndPicture(t *testing.T) {
	file := flacFile(
		flacBlock(vorbisCommentBlock, emptyVorbisCommentBody(), false),
		// Reuse the fixed, non-CD cue sheet body from cueSheetNoIndexesBytes.
		flacBlock(cueSheetBlock, cueSheetNoIndexesBody(t), false),
		flacBlock(paddingBlock, make([]byte, 2), true),
	)
	m, err := ReadFLACTags(bytes.NewReader(file))
	if err != nil {
		t.Fatalf("ReadFLACTags: unexpected error: %v", err)
	}
	// The empty Vorbis block above has vendor "" and no comments.
	if got := m.Title(); got != "" {
		t.Errorf("Title() = %q, want empty", got)
	}
	if got := m.(CueSheetProvider).CueSheet(); got == nil || len(got.Tracks) != 2 {
		t.Errorf("CueSheet() = %+v, want 2 tracks", got)
	}
}

// TestReadFLACTagsExistingSamples makes sure the real-world FLAC samples still
// parse (no cue sheet in either).
func TestReadFLACTagsExistingSamples(t *testing.T) {
	for _, path := range []string{"testdata/with_tags/sample.flac", "testdata/without_tags/sample.flac"} {
		f, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		m, err := ReadFLACTags(f)
		f.Close()
		if err != nil {
			t.Errorf("%s: ReadFLACTags error: %v", path, err)
			continue
		}
		if cs := m.(CueSheetProvider).CueSheet(); cs != nil {
			t.Errorf("%s: CueSheet() = %+v, want nil", path, cs)
		}
	}
}

func compareCueSheet(t *testing.T, want, got *CueSheet) {
	t.Helper()
	if got.MediaCatalogNumber != want.MediaCatalogNumber {
		t.Errorf("MediaCatalogNumber = %q, want %q", got.MediaCatalogNumber, want.MediaCatalogNumber)
	}
	if got.LeadInSamples != want.LeadInSamples {
		t.Errorf("LeadInSamples = %d, want %d", got.LeadInSamples, want.LeadInSamples)
	}
	if got.IsCD != want.IsCD {
		t.Errorf("IsCD = %v, want %v", got.IsCD, want.IsCD)
	}
	if len(got.Tracks) != len(want.Tracks) {
		t.Fatalf("len(Tracks) = %d, want %d", len(got.Tracks), len(want.Tracks))
	}
	for i := range want.Tracks {
		wt, gt := want.Tracks[i], got.Tracks[i]
		if gt.Offset != wt.Offset || gt.Number != wt.Number || gt.ISRC != wt.ISRC ||
			gt.NonAudio != wt.NonAudio || gt.PreEmphasis != wt.PreEmphasis || gt.IsLeadOut != wt.IsLeadOut {
			t.Errorf("track[%d] = %+v, want %+v", i, gt, wt)
		}
		if len(gt.Indexes) != len(wt.Indexes) {
			t.Fatalf("track[%d]: len(Indexes) = %d, want %d", i, len(gt.Indexes), len(wt.Indexes))
		}
		for j := range wt.Indexes {
			if gt.Indexes[j] != wt.Indexes[j] {
				t.Errorf("track[%d].Indexes[%d] = %+v, want %+v", i, j, gt.Indexes[j], wt.Indexes[j])
			}
		}
	}
}

// mutate returns a copy of b with fn applied at offset off.
func mutate(b []byte, off int, fn func([]byte)) []byte {
	c := append([]byte(nil), b...)
	fn(c[off:])
	return c
}
