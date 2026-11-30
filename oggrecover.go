// Copyright 2015, David Howden
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package tag

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
)

const (
	oggPageHeaderSize = 27
	oggMaxSegments    = 255
	// oggMaxPageSize is the largest possible Ogg page: a 27 byte header, a
	// 255 byte lacing table and up to 255*255 bytes of segment data.
	oggMaxPageSize = oggPageHeaderSize + oggMaxSegments + oggMaxSegments*255

	oggFlagContinued = 0x01
)

var (
	// ErrOGGResyncFailed is returned by ReadOGGTagsRecover when a corrupt
	// region could not be followed by a complete Ogg page within the limit
	// given by the caller.
	ErrOGGResyncFailed = errors.New("ogg: could not resynchronise within the skip limit")

	errOGGNoSync      = errors.New("ogg: no Ogg page sync word")
	errOGGBadVersion  = errors.New("ogg: unsupported Ogg page version")
	errOGGBadPageCRC  = errors.New("ogg: Ogg page CRC mismatch")
	oggPageMagicBytes = []byte("OggS")
)

// OGGSkipRange describes a contiguous range of input bytes that was discarded
// while resynchronising to the next complete Ogg page. Start is the offset of
// the first discarded byte and End is the offset of the first byte of the
// recovered page (so the discarded range is [Start, End)). Offsets are relative
// to the first byte read from the input.
type OGGSkipRange struct {
	Start int64
	End   int64
}

// OGGRecovery records the bounded recovery applied while reading an Ogg
// stream. Skipped holds one range per corrupt region that was successfully
// resynchronised, in input order.
type OGGRecovery struct {
	Skipped []OGGSkipRange
}

// TotalSkipped returns the total number of input bytes discarded while
// resynchronising.
func (r OGGRecovery) TotalSkipped() int64 {
	var n int64
	for _, s := range r.Skipped {
		n += s.End - s.Start
	}
	return n
}

// oggPacket is a reassembled Ogg packet together with the serial number of the
// logical stream it belongs to.
type oggPacket struct {
	serial uint32
	data   []byte
}

// oggPage is a complete, CRC-validated Ogg page.
type oggPage struct {
	header   oggPageHeader
	segments []byte
	data     []byte
	size     int
}

// oggPageReader reads Ogg pages from an underlying reader through a buffered
// view large enough to hold a maximal page. Pages are only consumed once they
// have been completely read and their CRC has been verified, which allows a
// caller to scan forward for the next valid page without losing data.
type oggPageReader struct {
	br  *bufio.Reader
	pos int64
}

func newOGGPageReader(r io.Reader) *oggPageReader {
	return &oggPageReader{
		br: bufio.NewReaderSize(r, oggMaxPageSize),
	}
}

// offset returns the offset of the next unread byte, relative to the start of
// the reader.
func (p *oggPageReader) offset() int64 {
	return p.pos
}

// skip consumes exactly n bytes.
func (p *oggPageReader) skip(n int) error {
	m, err := p.br.Discard(n)
	p.pos += int64(m)
	if err != nil {
		return err
	}
	if m != n {
		return io.ErrUnexpectedEOF
	}
	return nil
}

// peekPage parses and validates a page at the current offset without consuming
// it. A page is only accepted when the sync word, version, lacing data and CRC
// are all valid and the complete page (including its payload) is available.
func (p *oggPageReader) peekPage() (oggPage, error) {
	magic, err := p.br.Peek(len(oggPageMagicBytes))
	if err != nil {
		return oggPage{}, err
	}
	if !bytes.Equal(magic, oggPageMagicBytes) {
		return oggPage{}, errOGGNoSync
	}

	headerBytes, err := p.br.Peek(oggPageHeaderSize)
	if err != nil {
		return oggPage{}, err
	}
	var oh oggPageHeader
	if err := binary.Read(bytes.NewReader(headerBytes), binary.LittleEndian, &oh); err != nil {
		return oggPage{}, err
	}
	if oh.Version != 0 {
		return oggPage{}, errOGGBadVersion
	}

	// Read the lacing segment table and use it to work out the full page
	// length before asking for the payload.
	nseg := int(oh.Segments)
	withTable, err := p.br.Peek(oggPageHeaderSize + nseg)
	if err != nil {
		return oggPage{}, err
	}
	size := oggPageHeaderSize + nseg
	for _, s := range withTable[oggPageHeaderSize:] {
		size += int(s)
	}

	pageBytes, err := p.br.Peek(size)
	if err != nil {
		// The page is truncated (or declares more data than is present):
		// none of it may be used.
		return oggPage{}, err
	}

	// The CRC is calculated over the whole page with the CRC field zeroed.
	var header [oggPageHeaderSize]byte
	copy(header[:], pageBytes[:oggPageHeaderSize])
	header[22], header[23], header[24], header[25] = 0, 0, 0, 0
	crc := oggCRCUpdate(0, oggCRC32Poly04c11db7, header[:])
	crc = oggCRCUpdate(crc, oggCRC32Poly04c11db7, pageBytes[oggPageHeaderSize:size])
	if crc != oh.CRC {
		return oggPage{}, errOGGBadPageCRC
	}

	return oggPage{
		header:   oh,
		segments: append([]byte(nil), pageBytes[oggPageHeaderSize:oggPageHeaderSize+nseg]...),
		data:     append([]byte(nil), pageBytes[oggPageHeaderSize+nseg:size]...),
		size:     size,
	}, nil
}

// oggResyncStream holds the packet reassembly state of one logical stream.
type oggResyncStream struct {
	// buf holds the incomplete packet being reassembled. A nil buffer means
	// that no packet is pending.
	buf *bytes.Buffer
	// dropping reports that the beginning of the current packet was lost, so
	// every segment up to the end of that packet must be discarded.
	dropping bool
}

// oggResyncDemuxer demultiplexes an Ogg stream, optionally recovering from
// corrupt pages by scanning forward for the next complete, CRC-valid page.
type oggResyncDemuxer struct {
	pr       *oggPageReader
	maxSkip  int64
	streams  map[uint32]*oggResyncStream
	recovery OGGRecovery
}

// nextPage returns the next valid page. When the page at the current offset is
// malformed it scans forward for at most maxSkip bytes and records the skipped
// range. It returns recovered=true when bytes were discarded before the page.
func (d *oggResyncDemuxer) nextPage() (page oggPage, recovered bool, err error) {
	// A clean end of input between pages is not a corruption: report EOF just
	// like a strict read does.
	if b, perr := d.pr.br.Peek(1); len(b) == 0 && perr != nil {
		return oggPage{}, false, io.EOF
	}

	page, err = d.pr.peekPage()
	if err == nil {
		if err := d.pr.skip(page.size); err != nil {
			return oggPage{}, false, err
		}
		return page, false, nil
	}

	start := d.pr.offset()
	lastErr := err
	for skipped := int64(0); skipped < d.maxSkip; {
		if serr := d.pr.skip(1); serr != nil {
			return oggPage{}, false, fmt.Errorf("%w: reached end of input after offset %d: %v",
				ErrOGGResyncFailed, start, lastErr)
		}
		skipped++

		page, perr := d.pr.peekPage()
		if perr != nil {
			lastErr = perr
			continue
		}

		// Record the range before consuming the recovered page so End points
		// at the page's first byte.
		d.recovery.Skipped = append(d.recovery.Skipped, OGGSkipRange{
			Start: start,
			End:   d.pr.offset(),
		})
		if err := d.pr.skip(page.size); err != nil {
			return oggPage{}, false, err
		}
		return page, true, nil
	}

	return oggPage{}, false, fmt.Errorf(
		"%w: no valid page within %d bytes after offset %d: %v",
		ErrOGGResyncFailed, d.maxSkip, start, lastErr)
}

// Read reads one Ogg page and returns its completed packets. Packets spanning
// several pages are reassembled per serial number; reassembly state is never
// shared between serial numbers. When bytes were skipped, any state gathered
// before the gap is discarded because it cannot be continued reliably.
func (d *oggResyncDemuxer) Read() ([]oggPacket, error) {
	page, recovered, err := d.nextPage()
	if err != nil {
		return nil, err
	}

	if recovered {
		// The skipped bytes may have belonged to any logical stream, so no
		// pending packet can be trusted across the gap.
		d.streams = nil
	}
	if d.streams == nil {
		d.streams = map[uint32]*oggResyncStream{}
	}

	serial := page.header.SerialNumber
	st := d.streams[serial]
	if st == nil {
		st = &oggResyncStream{}
		d.streams[serial] = st
	}

	var buf *bytes.Buffer
	if page.header.Flags&oggFlagContinued == 0 {
		// A fresh packet starts on this page.
		st.dropping = false
	} else if st.dropping {
		// Still discarding the remainder of a packet whose beginning is lost.
	} else if st.buf != nil {
		buf = st.buf
	} else {
		// The page continues a packet whose beginning is not available (it
		// was before the start of input, in a corrupt region, or belongs to
		// another serial). Discard its leading fragment.
		st.dropping = true
	}
	st.buf = nil

	var packets []oggPacket
	var off int
	for _, s := range page.segments {
		seg := page.data[off : off+int(s)]
		off += int(s)

		if st.dropping {
			// The first segment shorter than 255 bytes terminates the packet
			// whose beginning was lost; it must not become a packet.
			if s < 255 {
				st.dropping = false
			}
			continue
		}

		if buf == nil {
			buf = &bytes.Buffer{}
		}
		buf.Write(seg)
		if s < 255 {
			packets = append(packets, oggPacket{
				serial: serial,
				data:   buf.Bytes(),
			})
			buf = nil
		}
	}
	st.buf = buf

	return packets, nil
}

// ReadOGGTagsRecover reads OGG metadata like ReadOGGTags, but instead of
// stopping at the first corrupt page it scans forward, for at most
// maxSkipBytes bytes per corrupt region, to the next complete Ogg page whose
// CRC validates. The byte ranges that were discarded are returned in the
// OGGRecovery value (also when an error is returned), with offsets relative to
// the first byte read from r.
//
// A page is only accepted after its entire header, lacing table and payload are
// present and its CRC matches. Sync words that appear inside payloads, pages
// with bad CRCs or unsupported versions and truncated pages are therefore never
// mistaken for data. A continuation page whose first half was lost does not
// produce a packet, and packet reassembly state is never carried across
// skipped bytes or between serial numbers.
//
// ReadOGGTags remains the strict entry point: it reports the first malformed
// page as an error instead of recovering.
func ReadOGGTagsRecover(r io.Reader, maxSkipBytes int64) (Metadata, OGGRecovery, error) {
	if maxSkipBytes < 0 {
		return nil, OGGRecovery{}, fmt.Errorf("ogg: invalid maximum skip of %d bytes", maxSkipBytes)
	}

	d := &oggResyncDemuxer{
		pr:      newOGGPageReader(r),
		maxSkip: maxSkipBytes,
	}
	for {
		packets, err := d.Read()
		if err != nil {
			return nil, d.recovery, err
		}

		for _, p := range packets {
			if m, ok, err := readOGGCommentPacket(p.data); ok {
				return m, d.recovery, err
			}
		}
	}
}

// readOGGCommentPacket returns the metadata held in a Vorbis comment or Opus
// tags packet. The bool result reports whether b was such a packet.
func readOGGCommentPacket(b []byte) (Metadata, bool, error) {
	var prefix []byte
	switch {
	case bytes.HasPrefix(b, vorbisCommentPrefix):
		prefix = vorbisCommentPrefix
	case bytes.HasPrefix(b, opusTagsPrefix):
		prefix = opusTagsPrefix
	default:
		return nil, false, nil
	}

	m := &metadataOGG{
		newMetadataVorbis(),
	}
	err := m.readVorbisComment(bytes.NewReader(b[len(prefix):]))
	return m, true, err
}
