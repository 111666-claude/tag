// Copyright 2015, David Howden
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package tag

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"testing"
)

// flacBytes assembles a synthetic FLAC stream: the "fLaC" marker followed by
// the supplied raw metadata blocks (each already including its 4-byte header)
// and a trailing audio payload so that overruns into "audio" are detectable.
func flacBytes(blocks ...[]byte) []byte {
	b := []byte("fLaC")
	for _, blk := range blocks {
		b = append(b, blk...)
	}
	return append(b, []byte("AUDIO-AUDIO-AUDIO")...)
}

// flacBlock builds a single metadata block with the given last-flag, type and
// payload. The payload length is encoded in the header from the payload itself.
func flacBlock(last bool, typ byte, payload []byte) []byte {
	h := byte(typ)
	if last {
		h |= 0x80
	}
	b := []byte{h, byte(len(payload) >> 16), byte(len(payload) >> 8), byte(len(payload))}
	return append(b, payload...)
}

// vorbisCommentPayload encodes a Vorbis comment block body (without the FLAC
// block header) containing the provided key=value comments.
func vorbisCommentPayload(vendor string, comments ...string) []byte {
	var b bytes.Buffer
	binary.Write(&b, binary.LittleEndian, uint32(len(vendor)))
	b.WriteString(vendor)
	binary.Write(&b, binary.LittleEndian, uint32(len(comments)))
	for _, c := range comments {
		binary.Write(&b, binary.LittleEndian, uint32(len(c)))
		b.WriteString(c)
	}
	return b.Bytes()
}

func TestFLACValidTwoBlocksAndReadPosition(t *testing.T) {
	commentPayload := vorbisCommentPayload("test-vendor",
		"TITLE=Block Title", "ARTIST=Block Artist")
	padding := make([]byte, 10)

	stream := flacBytes(
		flacBlock(false, 0, make([]byte, 34)), // stream info
		flacBlock(false, byte(vorbisCommentBlock), commentPayload),
		flacBlock(true, 1, padding), // padding is the last block
	)

	r := bytes.NewReader(stream)
	m, err := ReadFLACTags(r)
	if err != nil {
		t.Fatalf("ReadFLACTags: %v", err)
	}
	if got, want := m.Title(), "Block Title"; got != want {
		t.Errorf("Title() = %q, want %q", got, want)
	}
	if got, want := m.Artist(), "Block Artist"; got != want {
		t.Errorf("Artist() = %q, want %q", got, want)
	}

	// The reader must be positioned immediately after the last metadata block,
	// i.e. at the first audio byte -- not past it.
	wantPos := int64(len(stream) - len("AUDIO-AUDIO-AUDIO"))
	pos, err := r.Seek(0, io.SeekCurrent)
	if err != nil {
		t.Fatalf("Seek: %v", err)
	}
	if pos != wantPos {
		t.Errorf("read position = %d, want %d", pos, wantPos)
	}
	// The remaining bytes must be the untouched audio payload.
	rest, _ := io.ReadAll(r)
	if string(rest) != "AUDIO-AUDIO-AUDIO" {
		t.Errorf("remaining data = %q, want audio payload", rest)
	}
}

func TestFLACCommentInnerLengthOutOfBounds(t *testing.T) {
	// Build a valid comment payload, then corrupt the length of its single
	// comment to claim it is far longer than the enclosing block. A naive
	// parser would read into the following padding block (and audio) data.
	payload := vorbisCommentPayload("vendor", "TITLE=ShouldNotLeak")
	const claimed = 0x1000 // far larger than the block
	// Locate the comment-length field: 4 (vendorLen) + 6 (vendor) + 4 (count).
	off := 4 + len("vendor") + 4
	binary.LittleEndian.PutUint32(payload[off:], claimed)

	stream := flacBytes(
		flacBlock(false, 0, make([]byte, 34)),
		flacBlock(false, byte(vorbisCommentBlock), payload),
		flacBlock(true, 1, bytes.Repeat([]byte{0xAA}, 64)),
	)

	r := bytes.NewReader(stream)
	_, err := ReadFLACTags(r)
	if err == nil {
		t.Fatalf("ReadFLACTags succeeded, want error for oversized comment length")
	}
	if !errors.Is(err, ErrBlockLengthMismatch) {
		t.Errorf("error = %v, want ErrBlockLengthMismatch", err)
	}
	// The parser must not have consumed the padding block or audio payload:
	// its position must stay within the corrupted comment block.
	pos, _ := r.Seek(0, io.SeekCurrent)
	commentEnd := int64(4 + 4 + 34 + 4 + len(payload))
	if pos > commentEnd {
		t.Errorf("read position %d crossed comment block boundary %d", pos, commentEnd)
	}
}

func TestFLACCommentTrailingBytesInBlock(t *testing.T) {
	// A comment block whose internal structure ends before the declared block
	// length (extra trailing bytes) must be reported, not silently ignored.
	payload := append(vorbisCommentPayload("vendor", "TITLE=t"), 0xDE, 0xAD)
	stream := flacBytes(
		flacBlock(false, 0, make([]byte, 34)),
		flacBlock(true, byte(vorbisCommentBlock), payload),
	)
	if _, err := ReadFLACTags(bytes.NewReader(stream)); !errors.Is(err, ErrBlockLengthMismatch) {
		t.Errorf("error = %v, want ErrBlockLengthMismatch", err)
	}
}

func TestFLACPictureOversizedData(t *testing.T) {
	// A picture block whose claimed image data length exceeds the block's
	// declared size must error rather than read into following data.
	var p bytes.Buffer
	binary.Write(&p, binary.BigEndian, uint32(3))        // picture type: front cover
	binary.Write(&p, binary.BigEndian, uint32(10))       // MIME length
	p.WriteString("image/jpeg")                          // MIME
	binary.Write(&p, binary.BigEndian, uint32(0))        // description length
	binary.Write(&p, binary.BigEndian, uint32(1))        // width
	binary.Write(&p, binary.BigEndian, uint32(1))        // height
	binary.Write(&p, binary.BigEndian, uint32(24))       // depth
	binary.Write(&p, binary.BigEndian, uint32(0))        // colors
	binary.Write(&p, binary.BigEndian, uint32(0xFFFFFF)) // data length: huge
	p.WriteString("short")                               // far less data than claimed

	stream := flacBytes(
		flacBlock(false, 0, make([]byte, 34)),
		flacBlock(false, byte(pictureBlock), p.Bytes()),
		flacBlock(true, 1, bytes.Repeat([]byte{0xBB}, 64)),
	)
	r := bytes.NewReader(stream)
	_, err := ReadFLACTags(r)
	if err == nil {
		t.Fatalf("ReadFLACTags succeeded, want error for oversized picture")
	}
	if !errors.Is(err, ErrBlockLengthMismatch) {
		t.Errorf("error = %v, want ErrBlockLengthMismatch", err)
	}
	pos, _ := r.Seek(0, io.SeekCurrent)
	if wantMax := int64(4 + 4 + 34 + 4 + p.Len()); pos > wantMax {
		t.Errorf("read position %d crossed picture block boundary %d", pos, wantMax)
	}
}

func TestFLACTruncatedBlock(t *testing.T) {
	// A block header claims more payload than the stream provides. There is no
	// trailing audio here, so the stream genuinely ends mid-block.
	full := flacBlock(true, byte(vorbisCommentBlock), vorbisCommentPayload("vendor", "TITLE=t"))
	truncated := full[:len(full)-3] // chop the tail

	stream := append([]byte("fLaC"), flacBlock(false, 0, make([]byte, 34))...)
	stream = append(stream, truncated...)
	_, err := ReadFLACTags(bytes.NewReader(stream))
	if err == nil {
		t.Fatalf("ReadFLACTags succeeded, want error for truncated block")
	}
	if !errors.Is(err, ErrBlockTruncated) && !errors.Is(err, ErrBlockLengthMismatch) {
		t.Errorf("error = %v, want ErrBlockTruncated or ErrBlockLengthMismatch", err)
	}
}

func TestFLACTruncatedBlockHeader(t *testing.T) {
	// The stream ends in the middle of a metadata block header (only two of
	// the three length bytes are present).
	stream := append([]byte("fLaC"), flacBlock(false, 0, make([]byte, 34))...)
	stream = append(stream, 0x81, 0x00) // last-flag + type 1, then a partial length
	_, err := ReadFLACTags(bytes.NewReader(stream))
	if !errors.Is(err, ErrBlockTruncated) {
		t.Errorf("error = %v, want ErrBlockTruncated", err)
	}
}

func TestFLACMissingLastBlockFlag(t *testing.T) {
	// The final metadata block is not flagged last; the stream then ends, so
	// the parser must report the missing last-block flag instead of a bare EOF.
	stream := flacBytes(
		flacBlock(false, 0, make([]byte, 34)),
		flacBlock(false, 1, make([]byte, 8)),
	)
	// Strip the audio payload so the stream truly ends after the metadata.
	stream = stream[:len(stream)-len("AUDIO-AUDIO-AUDIO")]
	_, err := ReadFLACTags(bytes.NewReader(stream))
	if !errors.Is(err, ErrInvalidLastBlock) {
		t.Errorf("error = %v, want ErrInvalidLastBlock", err)
	}
}

func TestFLACValidPictureBlockAndFollowingTag(t *testing.T) {
	// A well-formed picture block must parse, and a subsequent comment block
	// must still be reached.
	var p bytes.Buffer
	binary.Write(&p, binary.BigEndian, uint32(3))
	binary.Write(&p, binary.BigEndian, uint32(10))
	p.WriteString("image/jpeg")
	binary.Write(&p, binary.BigEndian, uint32(3))
	p.WriteString("art")
	binary.Write(&p, binary.BigEndian, uint32(1))
	binary.Write(&p, binary.BigEndian, uint32(1))
	binary.Write(&p, binary.BigEndian, uint32(24))
	binary.Write(&p, binary.BigEndian, uint32(0))
	binary.Write(&p, binary.BigEndian, uint32(4))
	p.WriteString("\xFF\xD8\xFF\xD9")

	stream := flacBytes(
		flacBlock(false, 0, make([]byte, 34)),
		flacBlock(false, byte(pictureBlock), p.Bytes()),
		flacBlock(true, byte(vorbisCommentBlock), vorbisCommentPayload("v", "TITLE=AfterPicture")),
	)
	m, err := ReadFLACTags(bytes.NewReader(stream))
	if err != nil {
		t.Fatalf("ReadFLACTags: %v", err)
	}
	if got, want := m.Title(), "AfterPicture"; got != want {
		t.Errorf("Title() = %q, want %q", got, want)
	}
	pic := m.Picture()
	if pic == nil {
		t.Fatal("Picture() = nil, want picture")
	}
	if got, want := pic.MIMEType, "image/jpeg"; got != want {
		t.Errorf("MIMEType = %q, want %q", got, want)
	}
	if got, want := string(pic.Data), "\xFF\xD8\xFF\xD9"; got != want {
		t.Errorf("Data = %q, want %q", got, want)
	}
}

func TestFLACUnknownBlockUsesDeclaredLength(t *testing.T) {
	// An unknown block must be skipped using its declared length so that a
	// following, valid comment block is still parsed.
	unknown := flacBlock(false, 2, []byte("application-data"))
	stream := flacBytes(
		flacBlock(false, 0, make([]byte, 34)),
		unknown,
		flacBlock(true, byte(vorbisCommentBlock), vorbisCommentPayload("v", "TITLE=AfterUnknown")),
	)
	m, err := ReadFLACTags(bytes.NewReader(stream))
	if err != nil {
		t.Fatalf("ReadFLACTags: %v", err)
	}
	if got, want := m.Title(), "AfterUnknown"; got != want {
		t.Errorf("Title() = %q, want %q", got, want)
	}
}
