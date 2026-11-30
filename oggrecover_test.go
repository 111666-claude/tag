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
	"reflect"
	"strings"
	"testing"
)

// oggTestLacing splits packets into lacing segments and concatenates their
// data. Every packet is terminated by a lacing value below 255 (including an
// explicit 0 for packets whose length is a multiple of 255).
func oggTestLacing(packets ...[]byte) (lacing, data []byte) {
	for _, p := range packets {
		for len(p) >= 255 {
			lacing = append(lacing, 255)
			data = append(data, p[:255]...)
			p = p[255:]
		}
		lacing = append(lacing, byte(len(p)))
		data = append(data, p...)
	}
	return lacing, data
}

// oggTestPage builds a complete, CRC-valid Ogg page from explicit segments.
func oggTestPage(serial, seq uint32, flags byte, lacing, data []byte) []byte {
	b := []byte("OggS")
	b = append(b, 0, flags) // version 0, flags
	var tmp [8]byte
	b = append(b, tmp[:]...) // granule position
	binary.LittleEndian.PutUint32(tmp[:4], serial)
	b = append(b, tmp[:4]...)
	binary.LittleEndian.PutUint32(tmp[:4], seq)
	b = append(b, tmp[:4]...)
	b = append(b, 0, 0, 0, 0) // CRC placeholder
	b = append(b, byte(len(lacing)))
	b = append(b, lacing...)
	b = append(b, data...)

	crc := oggCRCUpdate(0, oggCRC32Poly04c11db7, b)
	binary.LittleEndian.PutUint32(b[22:26], crc)
	return b
}

// oggTestPacketPage builds a page holding whole packets.
func oggTestPacketPage(serial, seq uint32, flags byte, packets ...[]byte) []byte {
	lacing, data := oggTestLacing(packets...)
	return oggTestPage(serial, seq, flags, lacing, data)
}

// oggTestBadCRC returns a copy of page with its stored CRC corrupted. The page
// framing stays intact, so only a CRC check can reject it.
func oggTestBadCRC(page []byte) []byte {
	b := append([]byte(nil), page...)
	b[22] ^= 0xff
	return b
}

// oggTestCommentPacket builds a Vorbis comment packet with the given prefix
// (vorbisCommentPrefix or opusTagsPrefix) and "KEY=VALUE" comments.
func oggTestCommentPacket(prefix []byte, vendor string, comments ...string) []byte {
	b := append([]byte(nil), prefix...)
	var n [4]byte
	binary.LittleEndian.PutUint32(n[:], uint32(len(vendor)))
	b = append(b, n[:]...)
	b = append(b, vendor...)
	binary.LittleEndian.PutUint32(n[:], uint32(len(comments)))
	b = append(b, n[:]...)
	for _, c := range comments {
		binary.LittleEndian.PutUint32(n[:], uint32(len(c)))
		b = append(b, n[:]...)
		b = append(b, c...)
	}
	return b
}

func oggTestIdentPage(serial, seq uint32) []byte {
	return oggTestPacketPage(serial, seq, 0x02, []byte("\x01vorbis-identification"))
}

func readOGGRecover(t *testing.T, b []byte, maxSkip int64) (Metadata, OGGRecovery, error) {
	t.Helper()
	return ReadOGGTagsRecover(bytes.NewReader(b), maxSkip)
}

// TestReadOGGTagsRecoverAfterCorruptPage verifies that a complete comment page
// after a corrupt page is still read and that the skipped range is recorded
// exactly, while the strict entry point keeps failing.
func TestReadOGGTagsRecoverAfterCorruptPage(t *testing.T) {
	ident := oggTestIdentPage(1, 0)
	corrupt := oggTestBadCRC(oggTestPacketPage(1, 1, 0, []byte("broken page payload")))
	comment := oggTestPacketPage(1, 2, 0, oggTestCommentPacket(vorbisCommentPrefix, "vendor", "TITLE=Recovered", "ARTIST=Real Artist"))
	input := bytes.Join([][]byte{ident, corrupt, comment}, nil)

	if _, err := ReadOGGTags(bytes.NewReader(input)); err == nil {
		t.Fatal("ReadOGGTags on a corrupt page: expected an error, got nil")
	} else if !strings.Contains(err.Error(), "crc") {
		t.Errorf("ReadOGGTags error = %v, expected a CRC error", err)
	}

	m, rec, err := readOGGRecover(t, input, 1<<20)
	if err != nil {
		t.Fatalf("ReadOGGTagsRecover: %v", err)
	}
	if got, want := m.Title(), "Recovered"; got != want {
		t.Errorf("Title() = %q, expected %q", got, want)
	}
	if got, want := m.Artist(), "Real Artist"; got != want {
		t.Errorf("Artist() = %q, expected %q", got, want)
	}

	want := []OGGSkipRange{{
		Start: int64(len(ident)),
		End:   int64(len(ident) + len(corrupt)),
	}}
	if !reflect.DeepEqual(rec.Skipped, want) {
		t.Errorf("Skipped = %#v, expected %#v", rec.Skipped, want)
	}
	if got, want := rec.TotalSkipped(), int64(len(corrupt)); got != want {
		t.Errorf("TotalSkipped() = %d, expected %d", got, want)
	}
}

// TestReadOGGTagsRecoverCorruptCommentPacket verifies that a CRC-valid page
// whose comment packet itself is malformed is reported instead of being
// silently replaced by a later comment page.
func TestReadOGGTagsRecoverCorruptCommentPacket(t *testing.T) {
	ident := oggTestIdentPage(1, 0)
	// Declares a vendor length larger than the packet holds.
	bad := append([]byte(nil), vorbisCommentPrefix...)
	bad = append(bad, 0xff, 0xff, 0xff, 0x7f)
	badPacket := oggTestPacketPage(1, 1, 0, bad)
	good := oggTestPacketPage(1, 2, 0, oggTestCommentPacket(vorbisCommentPrefix, "vendor", "TITLE=Later"))
	input := bytes.Join([][]byte{ident, badPacket, good}, nil)

	m, _, err := readOGGRecover(t, input, 1<<20)
	if err == nil {
		t.Fatalf("ReadOGGTagsRecover: expected an error for a malformed comment packet, got %v", m)
	}
}

// TestReadOGGTagsRecoverFakeSyncWord verifies that an "OggS" sequence embedded
// in a corrupt page's payload (including a fully framed but CRC-broken fake
// page carrying a comment) is never accepted as a valid page.
func TestReadOGGTagsRecoverFakeSyncWord(t *testing.T) {
	ident := oggTestIdentPage(1, 0)

	fakeTag := oggTestCommentPacket(vorbisCommentPrefix, "vendor", "TITLE=Fake")
	fakePage := oggTestBadCRC(oggTestPacketPage(9, 0, 0, fakeTag))
	corrupt := oggTestBadCRC(oggTestPacketPage(1, 1, 0, fakePage))

	comment := oggTestPacketPage(1, 2, 0, oggTestCommentPacket(vorbisCommentPrefix, "vendor", "TITLE=Real"))
	input := bytes.Join([][]byte{ident, corrupt, comment}, nil)

	m, rec, err := readOGGRecover(t, input, 1<<20)
	if err != nil {
		t.Fatalf("ReadOGGTagsRecover: %v", err)
	}
	if got, want := m.Title(), "Real"; got != want {
		t.Errorf("Title() = %q, expected %q (fake sync word accepted?)", got, want)
	}

	want := []OGGSkipRange{{
		Start: int64(len(ident)),
		End:   int64(len(ident) + len(corrupt)),
	}}
	if !reflect.DeepEqual(rec.Skipped, want) {
		t.Errorf("Skipped = %#v, expected %#v", rec.Skipped, want)
	}
}

// TestReadOGGTagsRecoverOggSInValidPayload verifies that an "OggS" string in a
// valid page's payload does not confuse page framing.
func TestReadOGGTagsRecoverOggSInValidPayload(t *testing.T) {
	ident := oggTestPacketPage(1, 0, 0x02, []byte("\x01vorbisOggSOggSOggS"))
	comment := oggTestPacketPage(1, 1, 0, oggTestCommentPacket(vorbisCommentPrefix, "vendor", "TITLE=Embedded"))
	input := bytes.Join([][]byte{ident, comment}, nil)

	m, rec, err := readOGGRecover(t, input, 1<<20)
	if err != nil {
		t.Fatalf("ReadOGGTagsRecover: %v", err)
	}
	if got, want := m.Title(), "Embedded"; got != want {
		t.Errorf("Title() = %q, expected %q", got, want)
	}
	if len(rec.Skipped) != 0 {
		t.Errorf("Skipped = %#v, expected none", rec.Skipped)
	}
}

// TestReadOGGTagsRecoverTruncatedPage verifies both that a truncated page is
// rejected and that a valid page following it is still recoverable.
func TestReadOGGTagsRecoverTruncatedPage(t *testing.T) {
	t.Run("no following page", func(t *testing.T) {
		ident := oggTestIdentPage(1, 0)
		full := oggTestPacketPage(1, 1, 0, oggTestCommentPacket(vorbisCommentPrefix, "vendor", "TITLE=Truncated"))
		truncated := full[:len(full)-10]
		input := bytes.Join([][]byte{ident, truncated}, nil)

		m, _, err := readOGGRecover(t, input, 1<<20)
		if !errors.Is(err, ErrOGGResyncFailed) {
			t.Fatalf("ReadOGGTagsRecover error = %v, expected %v", err, ErrOGGResyncFailed)
		}
		if m != nil {
			t.Errorf("metadata = %v, expected nil for a truncated page", m)
		}
	})

	t.Run("valid page follows", func(t *testing.T) {
		ident := oggTestIdentPage(1, 0)
		full := oggTestPacketPage(1, 1, 0, oggTestCommentPacket(vorbisCommentPrefix, "vendor", "TITLE=Truncated"))
		truncated := full[:len(full)-10]
		comment := oggTestPacketPage(1, 2, 0, oggTestCommentPacket(vorbisCommentPrefix, "vendor", "TITLE=AfterTruncation"))
		input := bytes.Join([][]byte{ident, truncated, comment}, nil)

		m, rec, err := readOGGRecover(t, input, 1<<20)
		if err != nil {
			t.Fatalf("ReadOGGTagsRecover: %v", err)
		}
		if got, want := m.Title(), "AfterTruncation"; got != want {
			t.Errorf("Title() = %q, expected %q", got, want)
		}
		want := []OGGSkipRange{{
			Start: int64(len(ident)),
			End:   int64(len(ident) + len(truncated)),
		}}
		if !reflect.DeepEqual(rec.Skipped, want) {
			t.Errorf("Skipped = %#v, expected %#v", rec.Skipped, want)
		}
	})
}

// TestReadOGGTagsRecoverMissingFirstHalf verifies that a continuation page
// whose leading fragment was never seen cannot yield a packet.
func TestReadOGGTagsRecoverMissingFirstHalf(t *testing.T) {
	ident := oggTestIdentPage(1, 0)
	// A valid page flagged as a continuation, even though no earlier partial
	// packet exists for this serial: its whole content is a lost beginning.
	fragment := oggTestPacketPage(1, 1, oggFlagContinued,
		oggTestCommentPacket(vorbisCommentPrefix, "vendor", "TITLE=Fragment"))
	input := bytes.Join([][]byte{ident, fragment}, nil)

	m, _, err := readOGGRecover(t, input, 1<<20)
	if !errors.Is(err, io.EOF) {
		t.Fatalf("ReadOGGTagsRecover error = %v, expected EOF (no tag)", err)
	}
	if m != nil {
		t.Errorf("metadata = %v, expected nil: fragment must not become a tag", m)
	}
}

// TestReadOGGTagsRecoverContinuationAcrossGap verifies that the first half of
// a packet seen before a corrupt page is not spliced onto a continuation found
// after the gap.
func TestReadOGGTagsRecoverContinuationAcrossGap(t *testing.T) {
	ident := oggTestIdentPage(1, 0)

	packet := oggTestCommentPacket(vorbisCommentPrefix, "vendor", "TITLE=Spliced", "PAD="+strings.Repeat("x", 280))
	if len(packet) <= 255 {
		t.Fatalf("test packet too short to split: %d bytes", len(packet))
	}
	firstHalf := packet[:255]
	secondHalf := packet[255:]

	// First page: an incomplete packet (its only lacing value is 255).
	start := oggTestPage(1, 1, 0, []byte{255}, firstHalf)
	// Corrupt page in the middle of the packet.
	corrupt := oggTestBadCRC(oggTestPacketPage(1, 2, 0, []byte("garbage in the middle of the packet")))
	// Continuation completing the comment if (and only if) it is spliced with
	// the first half seen before the gap.
	lacing, data := oggTestLacing(secondHalf)
	end := oggTestPage(1, 3, oggFlagContinued, lacing, data)

	comment := oggTestPacketPage(1, 4, 0, oggTestCommentPacket(vorbisCommentPrefix, "vendor", "TITLE=Whole"))
	input := bytes.Join([][]byte{ident, start, corrupt, end, comment}, nil)

	m, rec, err := readOGGRecover(t, input, 1<<20)
	if err != nil {
		t.Fatalf("ReadOGGTagsRecover: %v", err)
	}
	if got, want := m.Title(), "Whole"; got != want {
		t.Errorf("Title() = %q, expected %q: continuation across the gap was spliced", got, want)
	}

	want := []OGGSkipRange{{
		Start: int64(len(ident) + len(start)),
		End:   int64(len(ident) + len(start) + len(corrupt)),
	}}
	if !reflect.DeepEqual(rec.Skipped, want) {
		t.Errorf("Skipped = %#v, expected %#v", rec.Skipped, want)
	}
}

// TestReadOGGTagsRecoverCrossSerialState verifies that packet state is kept per
// serial number and never used to complete another stream's packet.
func TestReadOGGTagsRecoverCrossSerialState(t *testing.T) {
	packet := oggTestCommentPacket(vorbisCommentPrefix, "vendor", "TITLE=CrossSerial", "PAD="+strings.Repeat("x", 280))

	// Serial 100 leaves an incomplete packet pending.
	a1 := oggTestPage(100, 0, 0, []byte{255}, packet[:255])
	// Serial 200 sends a continuation; serial 100's pending bytes must not be
	// used to complete it.
	lacing, data := oggTestLacing(packet[255:])
	b1 := oggTestPage(200, 0, oggFlagContinued, lacing, data)
	// Serial 200 then carries a complete comment packet of its own.
	b2 := oggTestPacketPage(200, 1, 0, oggTestCommentPacket(vorbisCommentPrefix, "vendor", "TITLE=Serial200"))

	input := bytes.Join([][]byte{a1, b1, b2}, nil)
	m, rec, err := readOGGRecover(t, input, 1<<20)
	if err != nil {
		t.Fatalf("ReadOGGTagsRecover: %v", err)
	}
	if got, want := m.Title(), "Serial200"; got != want {
		t.Errorf("Title() = %q, expected %q: state was shared between serials", got, want)
	}
	if len(rec.Skipped) != 0 {
		t.Errorf("Skipped = %#v, expected none", rec.Skipped)
	}

	// The demuxer must not emit a packet for serial 200 assembled from serial
	// 100's pending buffer.
	d := &oggResyncDemuxer{pr: newOGGPageReader(bytes.NewReader(bytes.Join([][]byte{a1, b1}, nil))), maxSkip: 0}
	packets, err := d.Read()
	if err != nil {
		t.Fatalf("demuxer.Read: %v", err)
	}
	for _, p := range packets {
		t.Errorf("unexpected packet for serial %d: %q", p.serial, p.data)
	}
}

// TestReadOGGTagsRecoverMultipageComment verifies that a comment packet split
// over several pages of the same stream is still reassembled.
func TestReadOGGTagsRecoverMultipageComment(t *testing.T) {
	ident := oggTestIdentPage(1, 0)
	packet := oggTestCommentPacket(vorbisCommentPrefix, "vendor", "TITLE=Multipage", "ALBUM=Split Album", "PAD="+strings.Repeat("x", 280))
	if len(packet) <= 300 {
		t.Fatalf("test packet too short to split: %d bytes", len(packet))
	}

	first := packet[:255]
	rest := packet[255:]
	// The first page holds one full (255 byte) segment, so the packet is
	// explicitly left incomplete; the rest is completed on the next page.
	p1 := oggTestPage(1, 1, 0, []byte{255}, first)
	lacing, data := oggTestLacing(rest)
	p2 := oggTestPage(1, 2, oggFlagContinued, lacing, data)

	input := bytes.Join([][]byte{ident, p1, p2}, nil)
	m, rec, err := readOGGRecover(t, input, 1<<20)
	if err != nil {
		t.Fatalf("ReadOGGTagsRecover: %v", err)
	}
	if got, want := m.Title(), "Multipage"; got != want {
		t.Errorf("Title() = %q, expected %q", got, want)
	}
	if got, want := m.Album(), "Split Album"; got != want {
		t.Errorf("Album() = %q, expected %q", got, want)
	}
	if len(rec.Skipped) != 0 {
		t.Errorf("Skipped = %#v, expected none", rec.Skipped)
	}
}

// TestReadOGGTagsRecoverSkipLimit verifies that recovery is bounded by the
// caller's limit and that a limit equal to the corrupt region is enough.
func TestReadOGGTagsRecoverSkipLimit(t *testing.T) {
	ident := oggTestIdentPage(1, 0)
	corrupt := oggTestBadCRC(oggTestPacketPage(1, 1, 0, []byte("corrupt payload of known size")))
	comment := oggTestPacketPage(1, 2, 0, oggTestCommentPacket(vorbisCommentPrefix, "vendor", "TITLE=WithinLimit"))
	input := bytes.Join([][]byte{ident, corrupt, comment}, nil)

	m, rec, err := readOGGRecover(t, input, int64(len(corrupt)-1))
	if !errors.Is(err, ErrOGGResyncFailed) {
		t.Fatalf("ReadOGGTagsRecover error = %v, expected %v", err, ErrOGGResyncFailed)
	}
	if m != nil {
		t.Errorf("metadata = %v, expected nil when the skip limit is too small", m)
	}
	// The recovered entry point reports the skip ranges it attempted, even on
	// failure.
	if len(rec.Skipped) != 0 {
		t.Errorf("Skipped = %#v, expected none for a failed resync", rec.Skipped)
	}

	m, rec, err = readOGGRecover(t, input, int64(len(corrupt)))
	if err != nil {
		t.Fatalf("ReadOGGTagsRecover with exact limit: %v", err)
	}
	if got, want := m.Title(), "WithinLimit"; got != want {
		t.Errorf("Title() = %q, expected %q", got, want)
	}
	if got, want := len(rec.Skipped), 1; got != want {
		t.Errorf("len(Skipped) = %d, expected %d", got, want)
	}
}

// TestReadOGGTagsRecoverMultipleRanges verifies that several corrupt regions
// are each recorded.
func TestReadOGGTagsRecoverMultipleRanges(t *testing.T) {
	ident := oggTestIdentPage(1, 0)
	corrupt1 := oggTestBadCRC(oggTestPacketPage(1, 1, 0, []byte("first broken region")))
	middle := oggTestPacketPage(1, 2, 0, []byte("\x01vorbis-audio"))
	corrupt2 := oggTestBadCRC(oggTestPacketPage(1, 3, 0, []byte("second broken region")))
	comment := oggTestPacketPage(1, 4, 0, oggTestCommentPacket(vorbisCommentPrefix, "vendor", "TITLE=TwoGaps"))
	input := bytes.Join([][]byte{ident, corrupt1, middle, corrupt2, comment}, nil)

	m, rec, err := readOGGRecover(t, input, 1<<20)
	if err != nil {
		t.Fatalf("ReadOGGTagsRecover: %v", err)
	}
	if got, want := m.Title(), "TwoGaps"; got != want {
		t.Errorf("Title() = %q, expected %q", got, want)
	}

	start2 := len(ident) + len(corrupt1) + len(middle)
	want := []OGGSkipRange{
		{Start: int64(len(ident)), End: int64(len(ident) + len(corrupt1))},
		{Start: int64(start2), End: int64(start2 + len(corrupt2))},
	}
	if !reflect.DeepEqual(rec.Skipped, want) {
		t.Errorf("Skipped = %#v, expected %#v", rec.Skipped, want)
	}
}

// TestReadOGGTagsRecoverClean verifies that a clean stream is read exactly like
// the strict entry point and records no skips.
func TestReadOGGTagsRecoverClean(t *testing.T) {
	ident := oggTestIdentPage(1, 0)
	comment := oggTestPacketPage(1, 1, 0, oggTestCommentPacket(opusTagsPrefix, "vendor", "TITLE=Opus Clean"))
	input := bytes.Join([][]byte{ident, comment}, nil)

	want, err := ReadOGGTags(bytes.NewReader(input))
	if err != nil {
		t.Fatalf("ReadOGGTags: %v", err)
	}
	got, rec, err := readOGGRecover(t, input, 0)
	if err != nil {
		t.Fatalf("ReadOGGTagsRecover: %v", err)
	}
	if got.Title() != want.Title() {
		t.Errorf("Title() = %q, expected %q", got.Title(), want.Title())
	}
	if len(rec.Skipped) != 0 {
		t.Errorf("Skipped = %#v, expected none", rec.Skipped)
	}
}

// TestReadOGGTagsRecoverInvalidLimit verifies that a negative limit is
// rejected instead of being treated as unlimited or zero.
func TestReadOGGTagsRecoverInvalidLimit(t *testing.T) {
	if _, _, err := ReadOGGTagsRecover(bytes.NewReader(nil), -1); err == nil {
		t.Fatal("ReadOGGTagsRecover with a negative limit: expected an error, got nil")
	}
}

// TestReadOGGTagsRecoverSampleFiles runs recovery over the existing clean
// sample files and checks that offsets are unaffected.
func TestReadOGGTagsRecoverSampleFiles(t *testing.T) {
	for _, path := range []string{
		"testdata/with_tags/sample.ogg",
		"testdata/with_tags/sample.multipage.ogg",
		"testdata/without_tags/sample.ogg",
	} {
		f, err := os.Open(path)
		if err != nil {
			t.Fatalf("open %s: %v", path, err)
		}
		want, err := ReadOGGTags(f)
		if err != nil {
			f.Close()
			t.Fatalf("%s: ReadOGGTags: %v", path, err)
		}
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			f.Close()
			t.Fatalf("%s: seek: %v", path, err)
		}
		got, rec, err := ReadOGGTagsRecover(f, 1<<20)
		f.Close()
		if err != nil {
			t.Fatalf("%s: ReadOGGTagsRecover: %v", path, err)
		}
		if got.Title() != want.Title() || got.Album() != want.Album() {
			t.Errorf("%s: got Title/Album %q/%q, expected %q/%q",
				path, got.Title(), got.Album(), want.Title(), want.Album())
		}
		if len(rec.Skipped) != 0 {
			t.Errorf("%s: Skipped = %#v, expected none", path, rec.Skipped)
		}
	}
}
