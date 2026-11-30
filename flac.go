// Copyright 2015, David Howden
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package tag

import (
	"bytes"
	"errors"
	"fmt"
	"io"
)

// blockType is a type which represents an enumeration of valid FLAC blocks
type blockType byte

// FLAC block types.
const (
	// Stream Info Block           0
	// Padding Block               1
	// Application Block           2
	// Seektable Block             3
	vorbisCommentBlock blockType = 4
	// Cue Sheet Block             5
	cueSheetBlock blockType = 5
	pictureBlock  blockType = 6
)

// ReadFLACTags reads FLAC metadata from the io.ReadSeeker, returning the resulting
// metadata in a Metadata implementation, or non-nil error if there was a problem.
// If the stream contains a CUESHEET metadata block the returned Metadata also
// implements CueSheetProvider.
func ReadFLACTags(r io.ReadSeeker) (Metadata, error) {
	flac, err := readString(r, 4)
	if err != nil {
		return nil, err
	}
	if flac != "fLaC" {
		return nil, errors.New("expected 'fLaC'")
	}

	m := &metadataFLAC{
		metadataVorbis: newMetadataVorbis(),
	}

	for {
		last, err := m.readFLACMetadataBlock(r)
		if err != nil {
			return nil, err
		}

		if last {
			break
		}
	}
	return m, nil
}

type metadataFLAC struct {
	*metadataVorbis
	cueSheet *CueSheet
}

// CueSheet returns the stream's CUESHEET metadata block, or nil if the stream
// does not contain one.
func (m *metadataFLAC) CueSheet() *CueSheet {
	return m.cueSheet
}

// readFLACBlockHeader reads a 4-byte FLAC metadata block header.
func readFLACBlockHeader(r io.Reader) (last bool, bt blockType, length int, err error) {
	blockHeader, err := readBytes(r, 1)
	if err != nil {
		return false, 0, 0, fmt.Errorf("flac: could not read metadata block header: %v", err)
	}

	if getBit(blockHeader[0], 7) {
		blockHeader[0] ^= (1 << 7)
		last = true
	}
	bt = blockType(blockHeader[0])

	length, err = readInt(r, 3)
	if err != nil {
		return false, 0, 0, fmt.Errorf("flac: could not read length of metadata block type %d: %v", bt, err)
	}
	return last, bt, length, nil
}

// readFLACBlockBody reads exactly blockLen bytes for a metadata block,
// ensuring that parsing is bounded by the length declared in the block
// header. A block which declares more data than the stream contains is
// reported as truncated.
func readFLACBlockBody(r io.Reader, bt blockType, blockLen int) ([]byte, error) {
	b, err := readBytes(r, uint(blockLen))
	if err != nil {
		return nil, fmt.Errorf("flac: metadata block type %d truncated: declared %d bytes: %v", bt, blockLen, err)
	}
	return b, nil
}

// skipFLACBlock discards the block body, reporting a truncation if fewer than
// the declared number of bytes are available.
func skipFLACBlock(r io.Reader, bt blockType, blockLen int) error {
	n, err := io.CopyN(io.Discard, r, int64(blockLen))
	if err != nil {
		return fmt.Errorf("flac: metadata block type %d truncated: declared %d bytes, read %d: %v", bt, blockLen, n, err)
	}
	return nil
}

func (m *metadataFLAC) readFLACMetadataBlock(r io.ReadSeeker) (last bool, err error) {
	last, bt, blockLen, err := readFLACBlockHeader(r)
	if err != nil {
		return false, err
	}

	switch bt {
	case vorbisCommentBlock:
		err = m.readFLACVorbisCommentBlock(r, blockLen)

	case pictureBlock:
		var b []byte
		b, err = readFLACBlockBody(r, bt, blockLen)
		if err == nil {
			err = m.readPictureBlock(bytes.NewReader(b))
		}

	case cueSheetBlock:
		m.cueSheet, err = readCueSheetBlock(r, blockLen)

	default:
		err = skipFLACBlock(r, bt, blockLen)
	}
	return
}

// readFLACVorbisCommentBlock parses a Vorbis comment block within the bounds
// declared by the block header. Any bytes left in the block after the comment
// data are skipped so that block traversal stays aligned.
func (m *metadataFLAC) readFLACVorbisCommentBlock(r io.Reader, blockLen int) error {
	b, err := readFLACBlockBody(r, vorbisCommentBlock, blockLen)
	if err != nil {
		return err
	}
	br := bytes.NewReader(b)
	if err := m.readVorbisComment(br); err != nil {
		return fmt.Errorf("flac: invalid vorbis comment block (declared %d bytes): %v", blockLen, err)
	}
	return nil
}

func (m *metadataFLAC) FileType() FileType {
	return FLAC
}
