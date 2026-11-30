// Copyright 2015, David Howden
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package tag

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
)

var (
	vorbisCommentPrefix = []byte("\x03vorbis")
	opusTagsPrefix      = []byte("OpusTags")
)

// Errors returned when reading Ogg containers.
var (
	// ErrOGGStreamNotFound is returned by ReadOGGStreamTags when the requested
	// serial number does not identify a logical stream in the container.
	ErrOGGStreamNotFound = errors.New("ogg: logical stream not found")

	errOGGBadSequence = errors.New("ogg: page sequence number out of order")
)

var oggCRC32Poly04c11db7 = oggCRCTable(0x04c11db7)

type crc32Table [256]uint32

func oggCRCTable(poly uint32) *crc32Table {
	var t crc32Table

	for i := 0; i < 256; i++ {
		crc := uint32(i) << 24
		for j := 0; j < 8; j++ {
			if crc&0x80000000 != 0 {
				crc = (crc << 1) ^ poly
			} else {
				crc <<= 1
			}
		}
		t[i] = crc
	}

	return &t
}

func oggCRCUpdate(crc uint32, tab *crc32Table, p []byte) uint32 {
	for _, v := range p {
		crc = (crc << 8) ^ tab[byte(crc>>24)^v]
	}
	return crc
}

type oggPageHeader struct {
	Magic           [4]byte // "OggS"
	Version         uint8
	Flags           uint8
	GranulePosition uint64
	SerialNumber    uint32
	SequenceNumber  uint32
	CRC             uint32
	Segments        uint8
}

const (
	oggFlagContinued = 0x01
	oggFlagBOS       = 0x02
	oggFlagEOS       = 0x04
)

// oggPacket is a reassembled Ogg packet together with the serial number of
// the logical stream it belongs to.
type oggPacket struct {
	serial uint32
	data   []byte
}

// oggStreamState tracks the reassembly state of a single logical stream.
type oggStreamState struct {
	// nextSeq is the sequence number expected on the next page of the stream.
	nextSeq uint32
	// buf holds the (possibly multi-page) packet currently being reassembled.
	buf *bytes.Buffer
	// started reports whether the stream has been seen at all (its BOS page
	// or, for a continuation, a referenced partial packet).
	started bool
	// ended reports that an EOS page has been consumed.
	ended bool
}

type oggDemuxer struct {
	streams map[uint32]*oggStreamState
}

// readOGGPage reads and validates a single Ogg page from r. It returns the
// page header (with its original CRC value), the lacing segment table and the
// raw page body. An error is returned for malformed page headers or CRC
// failures: callers must not treat any data from a page whose CRC failed as
// belonging to any logical stream.
func readOGGPage(r io.Reader) (oggPageHeader, []byte, []byte, error) {
	var oh oggPageHeader
	headerBuf := &bytes.Buffer{}
	if err := binary.Read(io.TeeReader(r, headerBuf), binary.LittleEndian, &oh); err != nil {
		return oh, nil, nil, err
	}

	if !bytes.Equal(oh.Magic[:], []byte("OggS")) {
		// TODO: seek for syncword?
		return oh, nil, nil, errors.New("expected 'OggS'")
	}

	segmentTable := make([]byte, oh.Segments)
	if _, err := io.ReadFull(r, segmentTable); err != nil {
		return oh, nil, nil, err
	}
	var segmentsSize int64
	for _, s := range segmentTable {
		segmentsSize += int64(s)
	}
	segmentsData := make([]byte, segmentsSize)
	if _, err := io.ReadFull(r, segmentsData); err != nil {
		return oh, nil, nil, err
	}

	headerBytes := headerBuf.Bytes()
	// reset CRC to zero in header before checksum
	headerBytes[22] = 0
	headerBytes[23] = 0
	headerBytes[24] = 0
	headerBytes[25] = 0
	crc := oggCRCUpdate(0, oggCRC32Poly04c11db7, headerBytes)
	crc = oggCRCUpdate(crc, oggCRC32Poly04c11db7, segmentTable)
	crc = oggCRCUpdate(crc, oggCRC32Poly04c11db7, segmentsData)
	if crc != oh.CRC {
		return oh, nil, nil, fmt.Errorf("expected crc %x != %x", oh.CRC, crc)
	}

	return oh, segmentTable, segmentsData, nil
}

// Read reads one Ogg page from r, reassembles its packets while keeping the
// serial number of the owning logical stream attached to every packet, and
// returns the completed packets (which may be empty when the page only carries
// a continuation of a multi-page packet). Multi-page packets are kept in a
// per-serial buffer so interleaved pages from other serials can never be mixed
// into them. A non-nil error is returned on malformed pages, CRC failures,
// missing continuations or out-of-order sequence numbers.
func (o *oggDemuxer) Read(r io.Reader) ([]oggPacket, error) {
	oh, segmentTable, segmentsData, err := readOGGPage(r)
	if err != nil {
		return nil, err
	}

	if o.streams == nil {
		o.streams = map[uint32]*oggStreamState{}
	}

	st, ok := o.streams[oh.SerialNumber]
	if !ok {
		st = &oggStreamState{}
		o.streams[oh.SerialNumber] = st
	}

	continued := oh.Flags&oggFlagContinued != 0
	bos := oh.Flags&oggFlagBOS != 0
	eos := oh.Flags&oggFlagEOS != 0

	switch {
	case bos:
		// A BOS page starts (or restarts, in a chained stream) the logical
		// stream: any earlier reassembly state for this serial is discarded,
		// and sequence numbering starts again at the BOS page's number.
		*st = oggStreamState{started: true, nextSeq: oh.SequenceNumber + 1}
		if continued {
			return nil, fmt.Errorf("ogg: BOS page for stream %d is marked as a continuation", oh.SerialNumber)
		}
	case continued && !st.started:
		return nil, fmt.Errorf("could not find continued packet %d", oh.SerialNumber)
	case !continued && !st.started:
		// First page seen for this serial without a BOS flag: accept it and
		// begin sequence tracking from this page.
		st.started = true
		st.nextSeq = oh.SequenceNumber + 1
	default:
		if st.ended {
			return nil, fmt.Errorf("ogg: page for ended stream %d", oh.SerialNumber)
		}
		if oh.SequenceNumber != st.nextSeq {
			return nil, fmt.Errorf("%w: stream %d expected page %d, got %d",
				errOGGBadSequence, oh.SerialNumber, st.nextSeq, oh.SequenceNumber)
		}
		st.nextSeq++
	}

	if continued {
		if st.buf == nil {
			return nil, fmt.Errorf("could not find continued packet %d", oh.SerialNumber)
		}
	} else {
		// A fresh packet starts on this page; abandon any dangling partial
		// packet left over from an earlier interrupted continuation.
		st.buf = &bytes.Buffer{}
	}

	var packets []oggPacket
	var p int
	for _, s := range segmentTable {
		st.buf.Write(segmentsData[p : p+int(s)])
		if s < 255 {
			packets = append(packets, oggPacket{
				serial: oh.SerialNumber,
				data:   st.buf.Bytes(),
			})
			st.buf = &bytes.Buffer{}
		}
		p += int(s)
	}

	if eos {
		// The stream is finished; drop any reassembly state. A later BOS page
		// (chained stream reusing the serial) starts cleanly.
		st.buf = nil
		st.ended = true
	}

	return packets, nil
}

// ReadOGGTags reads OGG metadata from the io.Reader, returning the resulting
// metadata in a Metadata implementation, or non-nil error if there was a problem.
// In a container that multiplexes or chains several logical streams, tags from
// the first logical stream carrying a Vorbis comment or Opus tags packet are
// returned; use ReadOGGStreamTags to select a specific stream by serial number.
// See http://www.xiph.org/vorbis/doc/Vorbis_I_spec.html
// and http://www.xiph.org/ogg/doc/framing.html for details.
// For Opus see https://tools.ietf.org/html/rfc7845
func ReadOGGTags(r io.Reader) (Metadata, error) {
	return readOGGTags(r, 0, false)
}

// ReadOGGStreamTags reads OGG metadata for the logical stream identified by
// serial. Pages belonging to other interleaved or chained logical streams are
// skipped, and multi-page comment packets are reassembled from pages carrying
// the same serial number, so tags can never be reported from the wrong stream.
// It returns ErrOGGStreamNotFound if no stream with the given serial number is
// present. CRC failures, bad page ordering and truncated comment packets are
// reported as errors instead of falling back to another stream's tags.
func ReadOGGStreamTags(r io.Reader, serial uint32) (Metadata, error) {
	return readOGGTags(r, serial, true)
}

func readOGGTags(r io.Reader, serial uint32, selectSerial bool) (Metadata, error) {
	od := &oggDemuxer{}
	seenSerial := false
	for {
		packets, err := od.Read(r)
		if err != nil {
			if selectSerial && err == io.EOF && !seenSerial {
				return nil, ErrOGGStreamNotFound
			}
			return nil, err
		}

		// Record the stream's presence at page level so a stream whose pages
		// contain no completed comment packet still counts as existing.
		if selectSerial {
			if st, ok := od.streams[serial]; ok && st.started {
				seenSerial = true
			}
		}

		for _, p := range packets {
			if selectSerial && p.serial != serial {
				continue
			}

			var prefix []byte
			switch {
			case bytes.HasPrefix(p.data, vorbisCommentPrefix):
				prefix = vorbisCommentPrefix
			case bytes.HasPrefix(p.data, opusTagsPrefix):
				prefix = opusTagsPrefix
			default:
				continue
			}

			m := &metadataOGG{
				newMetadataVorbis(),
			}
			if err := m.readVorbisComment(bytes.NewReader(p.data[len(prefix):])); err != nil {
				return nil, err
			}
			return m, nil
		}
	}
}

type metadataOGG struct {
	*metadataVorbis
}

func (m *metadataOGG) FileType() FileType {
	return OGG
}
