// Copyright 2015, David Howden
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package tag

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
)

var (
	// ErrBlockLengthMismatch is returned when a FLAC metadata block's internal
	// lengths disagree with the block's declared length. Reading never crosses
	// the block boundary to satisfy an oversized internal length.
	ErrBlockLengthMismatch = errors.New("flac: metadata block length mismatch")

	// ErrBlockTruncated is returned when a FLAC metadata block cannot be read in
	// full because the underlying stream ended early.
	ErrBlockTruncated = errors.New("flac: metadata block truncated")

	// ErrInvalidLastBlock is returned when the FLAC stream does not end with a
	// block flagged as the last metadata block.
	ErrInvalidLastBlock = errors.New("flac: last metadata block flag not set")
)

// limitedReader bounds reads to a single FLAC metadata block. Unlike
// io.LimitedReader it reports overruns and short reads with distinct errors,
// so callers can tell a malformed block from a truncated file.
type limitedReader struct {
	r         io.Reader
	remaining int
}

func newLimitedReader(r io.Reader, n int) *limitedReader {
	return &limitedReader{r: r, remaining: n}
}

// remainingBytes reports how many bytes are left in the bounded region.
func (l *limitedReader) remainingBytes() int {
	return l.remaining
}

// boundedReader is implemented by readers that know how many bytes remain.
type boundedReader interface {
	remainingBytes() int
}

func (l *limitedReader) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if l.remaining <= 0 {
		// The caller asked for more bytes than the block declared; refuse to
		// consume anything from the following block or audio data.
		return 0, ErrBlockLengthMismatch
	}
	if len(p) > l.remaining {
		p = p[:l.remaining]
	}
	n, err := l.r.Read(p)
	l.remaining -= n
	if err == io.EOF && l.remaining > 0 {
		return n, ErrBlockTruncated
	}
	return n, err
}

func getBit(b byte, n uint) bool {
	x := byte(1 << n)
	return (b & x) == x
}

func get7BitChunkedInt(b []byte) int {
	var n int
	for _, x := range b {
		n = n << 7
		n |= int(x)
	}
	return n
}

func getInt(b []byte) int {
	var n int
	for _, x := range b {
		n = n << 8
		n |= int(x)
	}
	return n
}

func readUint64LittleEndian(r io.Reader) (uint64, error) {
	b, err := readBytes(r, 8)
	if err != nil {
		return 0, err
	}
	return binary.LittleEndian.Uint64(b), nil
}

// readBytesMaxUpfront is the max up-front allocation allowed
const readBytesMaxUpfront = 10 << 20 // 10MB

func readBytes(r io.Reader, n uint) ([]byte, error) {
	// If the reader is bounded (e.g. a FLAC metadata block), reject an
	// oversized length before allocating, rather than attempting a huge
	// allocation and then discovering the data is not there.
	if b, ok := r.(boundedReader); ok {
		if rem := b.remainingBytes(); n > uint(rem) {
			return nil, ErrBlockLengthMismatch
		}
	}

	if n > readBytesMaxUpfront {
		b := &bytes.Buffer{}
		if _, err := io.CopyN(b, r, int64(n)); err != nil {
			return nil, err
		}
		return b.Bytes(), nil
	}

	b := make([]byte, n)
	_, err := io.ReadFull(r, b)
	if err != nil {
		return nil, err
	}
	return b, nil
}

func readString(r io.Reader, n uint) (string, error) {
	b, err := readBytes(r, n)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func readUint(r io.Reader, n uint) (uint, error) {
	x, err := readInt(r, n)
	if err != nil {
		return 0, err
	}
	return uint(x), nil
}

func readInt(r io.Reader, n uint) (int, error) {
	b, err := readBytes(r, n)
	if err != nil {
		return 0, err
	}
	return getInt(b), nil
}

func read7BitChunkedUint(r io.Reader, n uint) (uint, error) {
	b, err := readBytes(r, n)
	if err != nil {
		return 0, err
	}
	return uint(get7BitChunkedInt(b)), nil
}

func readUint32LittleEndian(r io.Reader) (uint32, error) {
	b, err := readBytes(r, 4)
	if err != nil {
		return 0, err
	}
	return binary.LittleEndian.Uint32(b), nil
}
