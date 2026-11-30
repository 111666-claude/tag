// Copyright 2015, David Howden
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package tag

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"testing"
)

// --- Synthetic Ogg page construction -------------------------------------
//
// The helpers below build deterministic Ogg containers from scratch so the
// tests are independent of external encoders. Pages are written with correct
// lacing tables and CRC-32 checksums, and multi-page packets are split across
// page boundaries to exercise continuation handling.

// buildVorbisCommentPacket builds a Vorbis comment header packet
// ("\x03vorbis" prefix) carrying the given TITLE=... comment.
func buildVorbisCommentPacket(title string) []byte {
	return buildCommentPacket(vorbisCommentPrefix, title)
}

// buildOpusTagsPacket builds an OpusTags comment packet carrying the given
// TITLE=... comment.
func buildOpusTagsPacket(title string) []byte {
	return buildCommentPacket(opusTagsPrefix, title)
}

func buildCommentPacket(prefix []byte, title string) []byte {
	return buildCommentPacketWithExtra(prefix, title, nil)
}

// buildLongCommentPacket builds a comment packet larger than 255 bytes so it
// can legitimately span Ogg pages (lacing only allows splits on 255-byte
// segment boundaries).
func buildLongCommentPacket(prefix []byte, title string) []byte {
	filler := bytes.Repeat([]byte("x"), 260)
	extra := [][]byte{append([]byte("FILLER="), filler...)}
	return buildCommentPacketWithExtra(prefix, title, extra)
}

func buildCommentPacketWithExtra(prefix []byte, title string, extra [][]byte) []byte {
	vendor := []byte("tag-test")
	comment := append([]byte("TITLE="), title...)
	comments := [][]byte{comment}
	comments = append(comments, extra...)

	buf := &bytes.Buffer{}
	buf.Write(prefix)
	_ = binary.Write(buf, binary.LittleEndian, uint32(len(vendor)))
	buf.Write(vendor)
	_ = binary.Write(buf, binary.LittleEndian, uint32(len(comments)))
	for _, c := range comments {
		_ = binary.Write(buf, binary.LittleEndian, uint32(len(c)))
		buf.Write(c)
	}
	return buf.Bytes()
}

// fakeIDHeader is a stand-in for the Vorbis identification / OpusHead packet
// that normally precedes the comment packet in a logical stream.
var fakeIDHeader = []byte{0x01, 'v', 'o', 'r', 'b', 'i', 's', 0x00}

// buildSegmentTable splits packet fragments into Ogg lacing values. A run of
// 255-byte segments is terminated by a 0 segment whenever a complete packet
// boundary falls exactly on a 255 multiple. Incomplete fragments (packet
// continues on the next page) deliberately omit the terminating value: their
// last lacing entry is 255, which is how Ogg marks a continuation.
func buildSegmentTable(fragmentSizes []int, complete []bool) []byte {
	var table []byte
	for i, size := range fragmentSizes {
		for size >= 255 {
			table = append(table, 255)
			size -= 255
		}
		if complete[i] {
			table = append(table, byte(size))
		} else if size > 0 {
			table = append(table, byte(size))
		}
	}
	return table
}

type oggPageSpec struct {
	serial   uint32
	seq      uint32
	flags    byte
	granule  uint64
	packets  [][]byte // packet data; a packet may span this page and the next
	complete []bool   // per packet: false means the packet continues on the next page
}

// buildOGGPage serialises one Ogg page, computing the CRC over the full page
// with the CRC field zeroed.
func buildOGGPage(spec oggPageSpec) []byte {
	var body []byte
	var fragmentSizes []int
	for _, pkt := range spec.packets {
		body = append(body, pkt...)
		fragmentSizes = append(fragmentSizes, len(pkt))
	}
	table := buildSegmentTable(fragmentSizes, spec.complete)

	header := &bytes.Buffer{}
	header.WriteString("OggS")
	header.WriteByte(0) // version
	header.WriteByte(spec.flags)
	_ = binary.Write(header, binary.LittleEndian, spec.granule)
	_ = binary.Write(header, binary.LittleEndian, spec.serial)
	_ = binary.Write(header, binary.LittleEndian, spec.seq)
	header.Write([]byte{0, 0, 0, 0}) // CRC placeholder
	header.WriteByte(byte(len(table)))

	page := append(header.Bytes(), table...)
	page = append(page, body...)

	crc := oggCRCUpdate(0, oggCRC32Poly04c11db7, page)
	binary.LittleEndian.PutUint32(page[22:26], crc)
	return page
}

// buildSingleStreamPages builds a minimal one-stream container: BOS page with
// an id packet, the comment packet (possibly split across pages) and an EOS
// page. splitAt > 0 forces the comment packet across a page boundary; it must
// be a multiple of 255 so the split lands on a legal lacing segment boundary.
func buildSingleStreamPages(serial uint32, commentPacket []byte, splitAt int) [][]byte {
	if splitAt <= 0 || splitAt >= len(commentPacket) {
		return [][]byte{
			buildOGGPage(oggPageSpec{
				serial:   serial,
				seq:      0,
				flags:    oggFlagBOS,
				packets:  [][]byte{fakeIDHeader, commentPacket},
				complete: []bool{true, true},
			}),
			buildOGGPage(oggPageSpec{
				serial:   serial,
				seq:      1,
				flags:    oggFlagEOS,
				packets:  [][]byte{{0xaa}},
				complete: []bool{true},
			}),
		}
	}
	if splitAt%255 != 0 {
		panic("splitAt must be a multiple of 255 for legal Ogg lacing")
	}

	first := commentPacket[:splitAt]
	rest := commentPacket[splitAt:]
	return [][]byte{
		buildOGGPage(oggPageSpec{
			serial:   serial,
			seq:      0,
			flags:    oggFlagBOS,
			packets:  [][]byte{fakeIDHeader, first},
			complete: []bool{true, false},
		}),
		buildOGGPage(oggPageSpec{
			serial:   serial,
			seq:      1,
			flags:    oggFlagContinued,
			packets:  [][]byte{rest},
			complete: []bool{true},
		}),
		buildOGGPage(oggPageSpec{
			serial:   serial,
			seq:      2,
			flags:    oggFlagEOS,
			packets:  [][]byte{{0xaa}},
			complete: []bool{true},
		}),
	}
}

// interleave merges page sets from several logical streams, round-robin style,
// preserving each stream's internal page order.
func interleave(streams ...[][]byte) []byte {
	var out []byte
	idx := make([]int, len(streams))
	for {
		progress := false
		for i := range streams {
			if idx[i] < len(streams[i]) {
				out = append(out, streams[i][idx[i]]...)
				idx[i]++
				progress = true
			}
		}
		if !progress {
			break
		}
	}
	return out
}

const (
	testSerialA uint32 = 0x11111111
	testSerialB uint32 = 0x22222222
	titleA             = "Stream A Title"
	titleB             = "Stream B Title"
)

// TestReadOGGStreamTagsMultiplexed builds two interleaved logical streams with
// different titles and checks that each serial resolves to its own tags, never
// the other stream's.
func TestReadOGGStreamTagsMultiplexed(t *testing.T) {
	streamA := buildSingleStreamPages(testSerialA, buildVorbisCommentPacket(titleA), 0)
	streamB := buildSingleStreamPages(testSerialB, buildVorbisCommentPacket(titleB), 0)
	data := interleave(streamA, streamB)

	for _, tc := range []struct {
		serial uint32
		title  string
	}{
		{testSerialA, titleA},
		{testSerialB, titleB},
	} {
		m, err := ReadOGGStreamTags(bytes.NewReader(data), tc.serial)
		if err != nil {
			t.Fatalf("serial %x: %v", tc.serial, err)
		}
		if m.Title() != tc.title {
			t.Errorf("serial %x: expected title %q, got %q", tc.serial, tc.title, m.Title())
		}
		if m.FileType() != OGG {
			t.Errorf("expected file type OGG, got %v", m.FileType())
		}
	}

	// The default entry point keeps its historical behaviour: the first
	// comment packet encountered in page order wins (stream A here).
	m, err := ReadOGGTags(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if m.Title() != titleA {
		t.Errorf("ReadOGGTags: expected %q, got %q", titleA, m.Title())
	}
}

// TestReadOGGStreamTagsMultipage checks a comment packet split across pages
// while pages from a second serial are interleaved in between: reassembly must
// stay attached to the owning serial.
func TestReadOGGStreamTagsMultipage(t *testing.T) {
	commentA := buildLongCommentPacket(vorbisCommentPrefix, titleA)
	if len(commentA) <= 255 {
		t.Fatalf("test packet too short to span pages: %d bytes", len(commentA))
	}
	streamA := buildSingleStreamPages(testSerialA, commentA, 255)
	streamB := buildSingleStreamPages(testSerialB, buildVorbisCommentPacket(titleB), 0)
	data := interleave(streamA, streamB)

	m, err := ReadOGGStreamTags(bytes.NewReader(data), testSerialA)
	if err != nil {
		t.Fatal(err)
	}
	if m.Title() != titleA {
		t.Errorf("multipage: expected %q, got %q", titleA, m.Title())
	}

	m, err = ReadOGGStreamTags(bytes.NewReader(data), testSerialB)
	if err != nil {
		t.Fatal(err)
	}
	if m.Title() != titleB {
		t.Errorf("multipage: expected %q, got %q", titleB, m.Title())
	}
}

// TestReadOGGStreamTagsContinuationIsolation interleaves a foreign stream's
// page between the two halves of a multi-page comment packet. The reassembled
// packet must contain only the owning serial's bytes.
func TestReadOGGStreamTagsContinuationIsolation(t *testing.T) {
	commentA := buildLongCommentPacket(vorbisCommentPrefix, titleA)
	streamA := buildSingleStreamPages(testSerialA, commentA, 255)
	streamB := buildSingleStreamPages(testSerialB, buildVorbisCommentPacket(titleB), 0)

	// Page order: A BOS (partial comment), B BOS+comment, B EOS, A continuation,
	// A EOS. The foreign pages land inside A's open continuation window.
	var data []byte
	data = append(data, streamA[0]...)
	for _, p := range streamB {
		data = append(data, p...)
	}
	for _, p := range streamA[1:] {
		data = append(data, p...)
	}

	m, err := ReadOGGStreamTags(bytes.NewReader(data), testSerialA)
	if err != nil {
		t.Fatal(err)
	}
	if m.Title() != titleA {
		t.Errorf("isolation: expected %q, got %q", titleA, m.Title())
	}
	if raw, _ := m.Raw()["title"].(string); raw != titleA {
		t.Errorf("isolation: raw title mismatch %q", raw)
	}

	m, err = ReadOGGStreamTags(bytes.NewReader(data), testSerialB)
	if err != nil {
		t.Fatal(err)
	}
	if m.Title() != titleB {
		t.Errorf("isolation: expected %q, got %q", titleB, m.Title())
	}
}

// TestReadOGGStreamTagsMissing checks that asking for an absent serial returns
// ErrOGGStreamNotFound rather than another stream's tags.
func TestReadOGGStreamTagsMissing(t *testing.T) {
	streamA := buildSingleStreamPages(testSerialA, buildVorbisCommentPacket(titleA), 0)
	data := interleave(streamA)

	_, err := ReadOGGStreamTags(bytes.NewReader(data), 0xdeadbeef)
	if !errors.Is(err, ErrOGGStreamNotFound) {
		t.Fatalf("expected ErrOGGStreamNotFound, got %v", err)
	}

	// Empty input: no streams at all.
	_, err = ReadOGGStreamTags(bytes.NewReader(nil), testSerialA)
	if !errors.Is(err, ErrOGGStreamNotFound) {
		t.Fatalf("empty input: expected ErrOGGStreamNotFound, got %v", err)
	}
}

// corruptCRC flips a byte in the page body and recomputes nothing, so the
// stored CRC no longer matches the page.
func corruptCRC(page []byte) []byte {
	out := append([]byte(nil), page...)
	// Flip a byte inside the page body (after the 27-byte header + segment table).
	segments := int(out[26])
	bodyStart := 27 + segments
	out[bodyStart] ^= 0xff
	return out
}

// TestReadOGGStreamTagsCRCFailure checks that a checksum failure on any page
// aborts parsing with an error instead of silently returning tags.
func TestReadOGGStreamTagsCRCFailure(t *testing.T) {
	streamA := buildSingleStreamPages(testSerialA, buildVorbisCommentPacket(titleA), 0)
	streamB := buildSingleStreamPages(testSerialB, buildVorbisCommentPacket(titleB), 0)

	// Corrupt stream B's BOS page. When it is placed before stream A's
	// comment page, even a reader targeting the intact serial A must surface
	// the CRC error instead of returning data from a corrupt container.
	streamB[0] = corruptCRC(streamB[0])
	data := append(append([]byte(nil), streamB[0]...), interleave(streamA, streamB[1:])...)

	if _, err := ReadOGGStreamTags(bytes.NewReader(data), testSerialB); err == nil {
		t.Fatal("expected CRC error for corrupt stream B, got nil")
	}
	if _, err := ReadOGGStreamTags(bytes.NewReader(data), testSerialA); err == nil {
		t.Fatal("expected CRC error to surface for stream A reader too, got nil")
	}
}

// TestReadOGGStreamTagsBadSequence reorders a stream's pages so its sequence
// numbers jump; parsing must fail with errOGGBadSequence rather than recover.
func TestReadOGGStreamTagsBadSequence(t *testing.T) {
	// A three-page stream whose comment packet spans pages: BOS seq 0,
	// continuation seq 1, EOS seq 2. Drop the continuation page so the EOS
	// page arrives with an unexpected sequence number.
	streamB := buildSingleStreamPages(testSerialB,
		buildLongCommentPacket(vorbisCommentPrefix, titleB), 255)

	var data []byte
	data = append(data, buildOGGPage(oggPageSpec{
		serial:   testSerialA,
		seq:      0,
		flags:    oggFlagBOS,
		packets:  [][]byte{fakeIDHeader},
		complete: []bool{true},
	})...)
	data = append(data, streamB[0]...) // B BOS, seq 0 (partial comment)
	// streamB[1] (continuation, seq 1) deliberately missing
	data = append(data, streamB[2]...) // B EOS, seq 2 -> expected seq 1

	_, err := ReadOGGStreamTags(bytes.NewReader(data), testSerialB)
	if !errors.Is(err, errOGGBadSequence) {
		t.Fatalf("expected errOGGBadSequence, got %v", err)
	}
}

// TestReadOGGStreamTagsChained builds a chained Ogg: the same serial appears in
// two sequential streams, each starting with a fresh BOS page. Tags from the
// first chain link must be returned, and sequence tracking must restart.
func TestReadOGGStreamTagsChained(t *testing.T) {
	firstLink := buildSingleStreamPages(testSerialA, buildVorbisCommentPacket("First Link"), 0)
	secondLink := buildSingleStreamPages(testSerialA, buildVorbisCommentPacket("Second Link"), 0)
	data := append(bytes.Join(firstLink, nil), bytes.Join(secondLink, nil)...)

	m, err := ReadOGGStreamTags(bytes.NewReader(data), testSerialA)
	if err != nil {
		t.Fatal(err)
	}
	if m.Title() != "First Link" {
		t.Errorf("chained: expected first link tags, got %q", m.Title())
	}
}

// TestReadOGGStreamTagsOpus checks the OpusTags prefix path with a serial and
// a multi-page comment packet.
func TestReadOGGStreamTagsOpus(t *testing.T) {
	streamA := buildSingleStreamPages(testSerialA, buildOpusTagsPacket(titleA), 0)
	streamB := buildSingleStreamPages(testSerialB, buildLongCommentPacket(opusTagsPrefix, titleB), 255)
	data := interleave(streamA, streamB)

	m, err := ReadOGGStreamTags(bytes.NewReader(data), testSerialB)
	if err != nil {
		t.Fatal(err)
	}
	if m.Title() != titleB {
		t.Errorf("opus: expected %q, got %q", titleB, m.Title())
	}
}

// TestReadOGGStreamTagsFromFiles checks the real-world samples still parse with
// the new entry point once their serial number is discovered.
func TestReadOGGStreamTagsFromFiles(t *testing.T) {
	for _, path := range []string{
		"testdata/with_tags/sample.ogg",
		"testdata/with_tags/sample.multipage.ogg",
	} {
		f, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		serial, err := firstOGGSerial(f)
		f.Close()
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}

		f, err = os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		m, err := ReadOGGStreamTags(f, serial)
		f.Close()
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		if m.Title() != "Test Title" {
			t.Errorf("%s: expected %q, got %q", path, "Test Title", m.Title())
		}
	}
}

// firstOGGSerial reads just enough of the container to learn its first serial
// number, mimicking how a caller would discover available streams.
func firstOGGSerial(r io.Reader) (uint32, error) {
	var hdr [27]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return 0, err
	}
	if string(hdr[0:4]) != "OggS" {
		return 0, errors.New("expected 'OggS'")
	}
	return binary.LittleEndian.Uint32(hdr[14:18]), nil
}
