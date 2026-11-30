// Copyright 2015, David Howden
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package tag

import (
	"bytes"
	"compress/zlib"
	"reflect"
	"testing"
)

func TestUnsynchroniser(t *testing.T) {
	tests := []struct {
		input  []byte
		output []byte
	}{
		{
			input:  []byte{},
			output: []byte{},
		},

		{
			input:  []byte{0x00},
			output: []byte{0x00},
		},

		{
			input:  []byte{0xFF},
			output: []byte{0xFF},
		},

		{
			input:  []byte{0xFF, 0x00},
			output: []byte{0xFF},
		},

		{
			input:  []byte{0xFF, 0x00, 0x00},
			output: []byte{0xFF, 0x00},
		},

		{
			input:  []byte{0xFF, 0x00, 0x01},
			output: []byte{0xFF, 0x01},
		},

		{
			input:  []byte{0xFF, 0x00, 0xFF, 0x00},
			output: []byte{0xFF, 0xFF},
		},

		{
			input:  []byte{0xFF, 0x00, 0xFF, 0xFF, 0x00},
			output: []byte{0xFF, 0xFF, 0xFF},
		},

		{
			input:  []byte{0x00, 0x01, 0x02},
			output: []byte{0x00, 0x01, 0x02},
		},
	}

	for ii, tt := range tests {
		r := bytes.NewReader(tt.input)
		ur := unsynchroniser{Reader: r}
		got := make([]byte, len(tt.output))
		n, err := ur.Read(got)
		if n != len(got) || err != nil {
			t.Errorf("[%d] got: n = %d, err = %v, expected: n = %d, err = nil", ii, n, err, len(got))
		}
		if !reflect.DeepEqual(got, tt.output) {
			t.Errorf("[%d] got: %v, expected %v", ii, got, tt.output)
		}
	}
}

func TestUnsynchroniserSplitReads(t *testing.T) {
	tests := []struct {
		input  []byte
		output []byte
		split  []int
	}{
		{
			input:  []byte{0x00, 0xFF, 0x00},
			output: []byte{0x00, 0xFF},
			split:  []int{1, 1},
		},

		{
			input:  []byte{0xFF, 0x00, 0x01},
			output: []byte{0xFF, 0x01},
			split:  []int{1, 1},
		},

		{
			input:  []byte{0xFF, 0x00, 0x01, 0x02},
			output: []byte{0xFF, 0x01, 0x02},
			split:  []int{1, 1, 1},
		},

		{
			input:  []byte{0xFF, 0x00, 0x01, 0x02},
			output: []byte{0xFF, 0x01, 0x02},
			split:  []int{2, 1},
		},

		{
			input:  []byte{0xFF, 0x00, 0x01, 0x02},
			output: []byte{0xFF, 0x01, 0x02},
			split:  []int{1, 2},
		},
	}

	for ii, tt := range tests {
		r := bytes.NewReader(tt.input)
		ur := unsynchroniser{Reader: r}
		var got []byte
		for i, l := range tt.split {
			chunk := make([]byte, l)
			n, err := ur.Read(chunk)
			if n != len(chunk) || err != nil {
				t.Errorf("[%d : %d] got: n = %d, err = %v, expected: n = %d, err = nil", ii, i, n, err, l)
			}
			got = append(got, chunk...)
		}
		if !reflect.DeepEqual(got, tt.output) {
			t.Errorf("[%d] got: %v, expected %v", ii, got, tt.output)
		}
	}
}

func TestGenreExpension(t *testing.T) {
	var tests = map[string]string{
		"Test":         "Test",
		"((17)":        "(17)",
		"(17) Test":    "Rock Test",
		"(17)Test":     "Rock Test",
		"(17)":         "Rock",
		"Test(17)":     "Test Rock",
		"Test (17)":    "Test Rock",
		"(17)(93)":     "Rock Psychedelic Rock",
		"(17)Test(93)": "Rock Test Psychedelic Rock",
		"(175)":        "Post-Punk",
		"(187)":        "Indie Rock",
		"(191)":        "Psybient",
	}
	for g, r := range tests {
		got := id3v2genre(g)

		if got != r {
			t.Errorf("[%v] got: %v, expected %v", g, got, r)
		}
	}
}

// id3v2TestSynchsafe encodes n as a 4-byte synchsafe integer.
func id3v2TestSynchsafe(n int) []byte {
	return []byte{
		byte(n >> 21 & 0x7F),
		byte(n >> 14 & 0x7F),
		byte(n >> 7 & 0x7F),
		byte(n & 0x7F),
	}
}

// id3v2TestUint32 encodes n as a 4-byte big-endian integer.
func id3v2TestUint32(n int) []byte {
	return []byte{byte(n >> 24), byte(n >> 16), byte(n >> 8), byte(n)}
}

func id3v2TestZlibCompress(t *testing.T, b []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := zlib.NewWriter(&buf)
	if _, err := w.Write(b); err != nil {
		t.Fatalf("zlib write: %v", err)
	}
	if err := w.Close(); err != nil {
		t.Fatalf("zlib close: %v", err)
	}
	return buf.Bytes()
}

// id3v2TestFrame builds a single ID3v2.3/2.4 frame.
func id3v2TestFrame(version Format, name string, flagByte1, flagByte2 byte, body []byte) []byte {
	var size []byte
	if version == ID3v2_4 {
		size = id3v2TestSynchsafe(len(body))
	} else {
		size = id3v2TestUint32(len(body))
	}
	out := append([]byte(name), size...)
	out = append(out, flagByte1, flagByte2)
	return append(out, body...)
}

// id3v2TestTag builds a full ID3v2.3/2.4 tag from the given frames.
func id3v2TestTag(version Format, frames ...[]byte) []byte {
	var body []byte
	for _, f := range frames {
		body = append(body, f...)
	}
	ver := byte(3)
	if version == ID3v2_4 {
		ver = 4
	}
	out := []byte{'I', 'D', '3', ver, 0x00, 0x00}
	out = append(out, id3v2TestSynchsafe(len(body))...)
	return append(out, body...)
}

// id3v2TestTextFrameBody returns the body of a UTF-8 text frame.
func id3v2TestTextFrameBody(s string) []byte {
	return append([]byte{0x03}, s...)
}

// id3v2TestCompressedFrameBody23 returns the body of an ID3v2.3 compressed
// frame: 4-byte big-endian decompressed size followed by zlib data.
func id3v2TestCompressedFrameBody23(t *testing.T, raw []byte) []byte {
	t.Helper()
	body := id3v2TestUint32(len(raw))
	return append(body, id3v2TestZlibCompress(t, raw)...)
}

// id3v2TestCompressedFrameBody24 returns the body of an ID3v2.4 compressed
// frame: 4-byte synchsafe decompressed size (data length indicator) followed
// by zlib data.
func id3v2TestCompressedFrameBody24(t *testing.T, raw []byte) []byte {
	t.Helper()
	body := id3v2TestSynchsafe(len(raw))
	return append(body, id3v2TestZlibCompress(t, raw)...)
}

func TestReadID3v2CompressedFrames(t *testing.T) {
	title := "Compressed Title"
	artist := "Plain Artist"

	tests := []struct {
		name string
		tag  []byte
	}{
		{
			name: "v2.3 compressed TIT2 followed by plain TPE1",
			tag: id3v2TestTag(ID3v2_3,
				// compression flag: format byte bit 7
				id3v2TestFrame(ID3v2_3, "TIT2", 0x00, 0x80, id3v2TestCompressedFrameBody23(t, id3v2TestTextFrameBody(title))),
				id3v2TestFrame(ID3v2_3, "TPE1", 0x00, 0x00, id3v2TestTextFrameBody(artist)),
			),
		},
		{
			name: "v2.4 compressed TIT2 followed by plain TPE1",
			tag: id3v2TestTag(ID3v2_4,
				// compression (bit 3) + data length indicator (bit 0)
				id3v2TestFrame(ID3v2_4, "TIT2", 0x00, 0x09, id3v2TestCompressedFrameBody24(t, id3v2TestTextFrameBody(title))),
				id3v2TestFrame(ID3v2_4, "TPE1", 0x00, 0x00, id3v2TestTextFrameBody(artist)),
			),
		},
		{
			name: "v2.3 uncompressed control",
			tag: id3v2TestTag(ID3v2_3,
				id3v2TestFrame(ID3v2_3, "TIT2", 0x00, 0x00, id3v2TestTextFrameBody(title)),
				id3v2TestFrame(ID3v2_3, "TPE1", 0x00, 0x00, id3v2TestTextFrameBody(artist)),
			),
		},
		{
			name: "v2.4 uncompressed control",
			tag: id3v2TestTag(ID3v2_4,
				id3v2TestFrame(ID3v2_4, "TIT2", 0x00, 0x00, id3v2TestTextFrameBody(title)),
				id3v2TestFrame(ID3v2_4, "TPE1", 0x00, 0x00, id3v2TestTextFrameBody(artist)),
			),
		},
	}

	for _, tt := range tests {
		m, err := ReadID3v2Tags(bytes.NewReader(tt.tag))
		if err != nil {
			t.Errorf("[%v] unexpected error: %v", tt.name, err)
			continue
		}
		if got := m.Title(); got != title {
			t.Errorf("[%v] got title %q, expected %q", tt.name, got, title)
		}
		if got := m.Artist(); got != artist {
			t.Errorf("[%v] got artist %q, expected %q", tt.name, got, artist)
		}
	}
}

func TestReadID3v2CompressedFramesErrors(t *testing.T) {
	rawTitle := id3v2TestTextFrameBody("Title")

	// validCompressed23 is a well-formed v2.3 compressed frame body used as a
	// base for corruptions.
	validCompressed23 := id3v2TestCompressedFrameBody23(t, rawTitle)
	validCompressed24 := id3v2TestCompressedFrameBody24(t, rawTitle)

	// truncatedZlib is a valid zlib stream with the tail cut off.
	truncatedZlib := id3v2TestZlibCompress(t, rawTitle)
	truncatedZlib = truncatedZlib[:len(truncatedZlib)-3]

	// declaredTooSmall declares fewer bytes than the data decompresses to.
	declaredTooSmall := append(id3v2TestUint32(len(rawTitle)-1), id3v2TestZlibCompress(t, rawTitle)...)

	// declaredBomb declares a decompressed size beyond the allowed limit.
	declaredBomb := append(id3v2TestUint32(maxID3v2DecompressedFrameSize+1), id3v2TestZlibCompress(t, rawTitle)...)

	tests := []struct {
		name string
		tag  []byte
	}{
		{
			name: "v2.3 compressed frame size smaller than length prefix",
			tag: id3v2TestTag(ID3v2_3,
				id3v2TestFrame(ID3v2_3, "TIT2", 0x00, 0x80, []byte{0x00, 0x01}),
			),
		},
		{
			name: "v2.3 corrupt zlib data",
			tag: id3v2TestTag(ID3v2_3,
				id3v2TestFrame(ID3v2_3, "TIT2", 0x00, 0x80, append(id3v2TestUint32(len(rawTitle)), 0xDE, 0xAD, 0xBE, 0xEF)),
			),
		},
		{
			name: "v2.3 truncated zlib stream",
			tag: id3v2TestTag(ID3v2_3,
				id3v2TestFrame(ID3v2_3, "TIT2", 0x00, 0x80, append(id3v2TestUint32(len(rawTitle)), truncatedZlib...)),
			),
		},
		{
			name: "v2.3 decompressed size mismatch",
			tag: id3v2TestTag(ID3v2_3,
				id3v2TestFrame(ID3v2_3, "TIT2", 0x00, 0x80, declaredTooSmall),
			),
		},
		{
			name: "v2.3 decompression bomb",
			tag: id3v2TestTag(ID3v2_3,
				id3v2TestFrame(ID3v2_3, "TIT2", 0x00, 0x80, declaredBomb),
			),
		},
		{
			name: "v2.4 compression without data length indicator",
			tag: id3v2TestTag(ID3v2_4,
				id3v2TestFrame(ID3v2_4, "TIT2", 0x00, 0x08, validCompressed24),
			),
		},
		{
			name: "v2.4 corrupt zlib data",
			tag: id3v2TestTag(ID3v2_4,
				id3v2TestFrame(ID3v2_4, "TIT2", 0x00, 0x09, append(id3v2TestSynchsafe(len(rawTitle)), 0xDE, 0xAD, 0xBE, 0xEF)),
			),
		},
		{
			name: "v2.4 decompressed size mismatch",
			tag: id3v2TestTag(ID3v2_4,
				id3v2TestFrame(ID3v2_4, "TIT2", 0x00, 0x09, append(id3v2TestSynchsafe(len(rawTitle)+5), id3v2TestZlibCompress(t, rawTitle)...)),
			),
		},
		{
			name: "v2.4 frame size smaller than data length indicator",
			tag: id3v2TestTag(ID3v2_4,
				id3v2TestFrame(ID3v2_4, "TIT2", 0x00, 0x01, []byte{0x00, 0x01}),
			),
		},
		{
			// sanity: the valid bodies used above must not be broken themselves
			name: "v2.3 valid compressed frame still parses",
			tag: id3v2TestTag(ID3v2_3,
				id3v2TestFrame(ID3v2_3, "TIT2", 0x00, 0x80, validCompressed23),
			),
		},
	}

	for _, tt := range tests {
		_, err := ReadID3v2Tags(bytes.NewReader(tt.tag))
		if tt.name == "v2.3 valid compressed frame still parses" {
			if err != nil {
				t.Errorf("[%v] unexpected error: %v", tt.name, err)
			}
			continue
		}
		if err == nil {
			t.Errorf("[%v] expected error, got nil", tt.name)
		}
	}
}
