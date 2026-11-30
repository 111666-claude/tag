// Copyright 2015, David Howden
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package tag

import (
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
	// Cue Sheet Block             5
	vorbisCommentBlock blockType = 4
	pictureBlock       blockType = 6
)

// ReadFLACTags reads FLAC metadata from the io.ReadSeeker, returning the resulting
// metadata in a Metadata implementation, or non-nil error if there was a problem.
func ReadFLACTags(r io.ReadSeeker) (Metadata, error) {
	flac, err := readString(r, 4)
	if err != nil {
		return nil, err
	}
	if flac != "fLaC" {
		return nil, errors.New("expected 'fLaC'")
	}

	m := &metadataFLAC{
		newMetadataVorbis(),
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
}

// isShortRead reports whether err indicates the stream ended before the
// requested number of bytes could be read.
func isShortRead(err error) bool {
	return err == io.EOF || err == io.ErrUnexpectedEOF || errors.Is(err, ErrBlockTruncated)
}

func (m *metadataFLAC) readFLACMetadataBlock(r io.ReadSeeker) (last bool, err error) {
	blockHeader, err := readBytes(r, 1)
	if err != nil {
		if err == io.EOF {
			// The stream ended without a block carrying the last-metadata flag.
			return false, ErrInvalidLastBlock
		}
		return false, err
	}

	if getBit(blockHeader[0], 7) {
		blockHeader[0] ^= (1 << 7)
		last = true
	}

	blockLen, err := readInt(r, 3)
	if err != nil {
		if isShortRead(err) {
			return false, ErrBlockTruncated
		}
		return false, err
	}
	// readInt(3) yields 0..2^24-1, so the block length is always in range.

	bt := blockType(blockHeader[0])
	if bt == 127 {
		return false, errors.New("flac: invalid metadata block type 127")
	}

	// All block payload reads go through a reader bounded to the declared block
	// length, so a corrupt inner length (or an oversized picture) can never
	// consume bytes belonging to the next metadata block or the audio frames.
	block := newLimitedReader(r, blockLen)

	switch bt {
	case vorbisCommentBlock:
		err = m.readVorbisComment(block)

	case pictureBlock:
		err = m.readPictureBlock(block)

	default:
		_, err = io.CopyN(io.Discard, block, int64(blockLen))
	}
	if err != nil {
		if isShortRead(err) {
			err = ErrBlockTruncated
		}
		return last, fmt.Errorf("flac: reading metadata block type %d: %w", bt, err)
	}

	if block.remaining != 0 {
		// The block payload left bytes unused: its internal lengths are
		// inconsistent with the declared block length.
		used := blockLen - block.remaining
		return last, fmt.Errorf("flac: metadata block type %d declared %d bytes but only %d were used: %w",
			bt, blockLen, used, ErrBlockLengthMismatch)
	}
	return last, nil
}

func (m *metadataFLAC) FileType() FileType {
	return FLAC
}
