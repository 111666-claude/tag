// Copyright 2015, David Howden
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package tag

import (
	"bytes"
	"encoding/binary"
	"os"
	"strings"
	"testing"
)

// atom builds an atom with an 8-byte header and the given payload.
func atom(name string, payload ...[]byte) []byte {
	body := bytes.Join(payload, nil)
	b := make([]byte, 8, 8+len(body))
	binary.BigEndian.PutUint32(b[:4], uint32(8+len(body)))
	copy(b[4:8], name)
	return append(b, body...)
}

// extendedAtom builds an atom with a 64-bit ("size == 1") extended header.
func extendedAtom(name string, payload ...[]byte) []byte {
	body := bytes.Join(payload, nil)
	b := make([]byte, 16, 16+len(body))
	binary.BigEndian.PutUint32(b[:4], 1)
	copy(b[4:8], name)
	binary.BigEndian.PutUint64(b[8:16], uint64(16+len(body)))
	return append(b, body...)
}

// freeAtom builds an extended-length "free" atom, the shape produced by some
// encoders before a normal moov/udta/meta/ilst tree.
func freeAtom() []byte {
	// 16-byte extended header plus one payload byte.
	b := make([]byte, 16, 17)
	binary.BigEndian.PutUint32(b[:4], 1)
	copy(b[4:8], "free")
	binary.BigEndian.PutUint64(b[8:16], 17)
	return append(b, 0)
}

func ftypAtom() []byte {
	return atom("ftyp", []byte("M4A "), []byte{0, 0, 2, 0}, []byte("isomiso2"))
}

// dataAtom builds a "data" sub-atom with the given class/type code and value.
func dataAtom(class byte, value []byte) []byte {
	payload := []byte{0, 0, 0, class, 0, 0, 0, 0}
	return atom("data", append(payload, value...))
}

// textEntry builds an ilst entry such as ©nam containing a text data atom.
func textEntry(name, value string) []byte {
	return atom(name, dataAtom(1, []byte(value)))
}

// ilstWith builds moov/udta/meta/ilst around the provided ilst entries.
func ilstWith(entries ...[]byte) []byte {
	// meta has a 4-byte version/flags field before its children.
	meta := atom("meta", []byte{0, 0, 0, 0}, atom("ilst", entries...))
	return atom("moov", atom("udta", meta))
}

func readBytesOrFail(t *testing.T, b []byte) (Metadata, error) {
	t.Helper()
	return ReadAtoms(bytes.NewReader(b))
}

func TestExtendedFreeThenTags(t *testing.T) {
	// ftyp, an extended-length free atom (64-bit size), then the tag tree.
	file := bytes.Join([][]byte{
		ftypAtom(),
		freeAtom(),
		ilstWith(textEntry("\xa9nam", "Extended Title")),
	}, nil)

	m, err := readBytesOrFail(t, file)
	if err != nil {
		t.Fatalf("ReadAtoms: %v", err)
	}
	if got := m.Title(); got != "Extended Title" {
		t.Errorf("Title() = %q, want %q", got, "Extended Title")
	}
}

func TestExtended64BitContainer(t *testing.T) {
	// The moov/udta/meta/ilst containers themselves use 64-bit sizes.
	meta := extendedAtom("meta", []byte{0, 0, 0, 0}, extendedAtom("ilst", textEntry("\xa9nam", "Wide Atom")))
	file := bytes.Join([][]byte{ftypAtom(), extendedAtom("moov", extendedAtom("udta", meta))}, nil)

	m, err := readBytesOrFail(t, file)
	if err != nil {
		t.Fatalf("ReadAtoms: %v", err)
	}
	if got := m.Title(); got != "Wide Atom" {
		t.Errorf("Title() = %q, want %q", got, "Wide Atom")
	}
}

func TestTopLevelSizeZeroExtendsToEnd(t *testing.T) {
	// A zero-sized top-level atom extends to EOF; tags live inside it.
	tree := ilstWith(textEntry("\xa9nam", "To EOF"))
	b := make([]byte, 8, 8+len(tree))
	copy(b[4:8], "moov")
	b = append(b, tree...)
	file := bytes.Join([][]byte{ftypAtom(), b}, nil)

	m, err := readBytesOrFail(t, file)
	if err != nil {
		t.Fatalf("ReadAtoms: %v", err)
	}
	if got := m.Title(); got != "To EOF" {
		t.Errorf("Title() = %q, want %q", got, "To EOF")
	}
}

func TestZeroSizeNestedAtomRejected(t *testing.T) {
	// A zero size is only valid for a top-level atom; nested it must error.
	inner := make([]byte, 8)
	copy(inner[4:8], "free")
	file := atom("moov", inner)

	if _, err := readBytesOrFail(t, file); err == nil {
		t.Fatal("ReadAtoms: expected error for nested zero-sized atom, got nil")
	} else if !strings.Contains(err.Error(), "zero size") {
		t.Errorf("ReadAtoms error = %v, want mention of zero size", err)
	}
}

func TestChildCrossesParentBoundary(t *testing.T) {
	// The ilst claims to be 8 bytes longer than its parent lets it be: the
	// child ends 4 bytes past the end of udta.
	ilst := atom("ilst", dataAtom(1, []byte("x"))) // 8 + (8 + 9)
	// udta is 4 bytes shorter than ilst.
	udtaSize := 8 + len(ilst) - 4
	udta := make([]byte, 8, udtaSize)
	binary.BigEndian.PutUint32(udta[:4], uint32(udtaSize))
	copy(udta[4:8], "udta")
	udta = append(udta, ilst...)

	if _, err := readBytesOrFail(t, atom("moov", udta)); err == nil {
		t.Fatal("ReadAtoms: expected error for child crossing parent boundary, got nil")
	} else if !strings.Contains(err.Error(), "past the end of its parent") {
		t.Errorf("ReadAtoms error = %v, want mention of parent boundary", err)
	}
}

func TestAtomCrossesFileEnd(t *testing.T) {
	// A top-level atom claims more bytes than the file has.
	b := make([]byte, 8)
	binary.BigEndian.PutUint32(b[:4], 100)
	copy(b[4:8], "free")

	if _, err := readBytesOrFail(t, b); err == nil {
		t.Fatal("ReadAtoms: expected error for atom past end of file, got nil")
	}
}

func TestExtendedAtomHugeSizeRejected(t *testing.T) {
	// A 64-bit size that would overflow a naive int64 computation.
	b := make([]byte, 16)
	binary.BigEndian.PutUint32(b[:4], 1)
	copy(b[4:8], "free")
	binary.BigEndian.PutUint64(b[8:16], ^uint64(0))

	if _, err := readBytesOrFail(t, b); err == nil {
		t.Fatal("ReadAtoms: expected error for huge extended size, got nil")
	}
}

func TestExtendedAtomTooSmallRejected(t *testing.T) {
	// An extended size smaller than its own header is invalid.
	b := make([]byte, 16)
	binary.BigEndian.PutUint32(b[:4], 1)
	copy(b[4:8], "free")
	binary.BigEndian.PutUint64(b[8:16], 8)

	if _, err := readBytesOrFail(t, b); err == nil {
		t.Fatal("ReadAtoms: expected error for undersized extended atom, got nil")
	}
}

func TestTruncatedExtendedHeader(t *testing.T) {
	// "size == 1" but nothing follows the regular header.
	b := make([]byte, 8)
	binary.BigEndian.PutUint32(b[:4], 1)
	copy(b[4:8], "free")

	if _, err := readBytesOrFail(t, b); err == nil {
		t.Fatal("ReadAtoms: expected error for truncated extended header, got nil")
	}
}

func TestTruncatedAtomHeader(t *testing.T) {
	b := bytes.Join([][]byte{ftypAtom(), {0, 0, 0}}, nil)

	if _, err := readBytesOrFail(t, b); err == nil {
		t.Fatal("ReadAtoms: expected error for trailing partial header, got nil")
	} else if !strings.Contains(err.Error(), "incomplete atom header") {
		t.Errorf("ReadAtoms error = %v, want mention of incomplete atom header", err)
	}
}

func TestUndersizedAtomRejected(t *testing.T) {
	// Atom sizes 2..7 cannot even hold their own header.
	for size := uint32(2); size < 8; size++ {
		b := make([]byte, 8)
		binary.BigEndian.PutUint32(b[:4], size)
		copy(b[4:8], "free")
		if _, err := readBytesOrFail(t, b); err == nil {
			t.Errorf("ReadAtoms(size=%d): expected error, got nil", size)
		}
	}
}

func TestUnknownAtomSkippedInsideContainer(t *testing.T) {
	// An unknown atom before the ilst tag must be skipped without disturbing
	// the enclosing range walk.
	file := bytes.Join([][]byte{
		ftypAtom(),
		atom("moov", atom("udta", atom("meta", []byte{0, 0, 0, 0},
			atom("hdlr", []byte("some handler data")),
			atom("ilst", textEntry("\xa9nam", "After Unknown")),
		))),
	}, nil)

	m, err := readBytesOrFail(t, file)
	if err != nil {
		t.Fatalf("ReadAtoms: %v", err)
	}
	if got := m.Title(); got != "After Unknown" {
		t.Errorf("Title() = %q, want %q", got, "After Unknown")
	}
}

func TestCustomAtomAfterExtendedFree(t *testing.T) {
	// A "----" atom with a known mean must still be decoded.
	custom := atom("----",
		atom("mean", []byte{0, 0, 0, 0}, []byte("com.apple.iTunes")),
		atom("name", []byte{0, 0, 0, 0}, []byte("author")),
		dataAtom(1, []byte("Test Author")),
	)
	file := bytes.Join([][]byte{ftypAtom(), freeAtom(), ilstWith(custom)}, nil)

	m, err := readBytesOrFail(t, file)
	if err != nil {
		t.Fatalf("ReadAtoms: %v", err)
	}
	if got := m.Raw()["author"]; got != "\x00\x00\x00\x00Test Author" {
		t.Errorf(`Raw()["author"] = %q, want %q`, got, "\x00\x00\x00\x00Test Author")
	}
}

func TestCustomAtomChildCrossesBoundary(t *testing.T) {
	// A sub-atom of "----" must not extend beyond the "----" atom itself.
	// Build "data" that is 4 bytes too long for the enclosing "----".
	data := dataAtom(1, []byte("value"))
	b := make([]byte, 8, 8+len(data))
	binary.BigEndian.PutUint32(b[:4], uint32(8+len(data)-4))
	copy(b[4:8], "----")
	b = append(b, data...)

	if _, err := readBytesOrFail(t, atom("ilst", b)); err == nil {
		t.Fatal("ReadAtoms: expected error for ---- sub-atom crossing boundary, got nil")
	}
}

func TestExistingSamplesUnaffected(t *testing.T) {
	// The original sample files must keep their previous metadata, including
	// artwork extraction through covr.
	tests := []struct {
		path  string
		title string
	}{
		{"testdata/with_tags/sample.m4a", "Test Title"},
		{"testdata/with_tags/sample.mp4", "Test Title"},
	}
	for _, tt := range tests {
		f, err := os.Open(tt.path)
		if err != nil {
			t.Fatal(err)
		}
		m, err := ReadAtoms(f)
		f.Close()
		if err != nil {
			t.Fatalf("%s: ReadAtoms: %v", tt.path, err)
		}
		if got := m.Title(); got != tt.title {
			t.Errorf("%s: Title() = %q, want %q", tt.path, got, tt.title)
		}
		if got, want := m.Album(), "Test Album"; got != want {
			t.Errorf("%s: Album() = %q, want %q", tt.path, got, want)
		}
	}
}

func TestPictureFromCovrAfterExtendedFree(t *testing.T) {
	// "covr" with an implicit class and a PNG header must still be recognised
	// as artwork when it follows an extended-length free atom.
	png := []byte{137, 80, 78, 71, 13, 10, 26, 10, 1, 2, 3, 4}
	covr := atom("covr", dataAtom(0, png))
	file := bytes.Join([][]byte{ftypAtom(), freeAtom(), ilstWith(covr)}, nil)

	m, err := readBytesOrFail(t, file)
	if err != nil {
		t.Fatalf("ReadAtoms: %v", err)
	}
	p := m.Picture()
	if p == nil {
		t.Fatal("Picture() = nil, want PNG artwork")
	}
	if p.Ext != "png" || p.MIMEType != "image/png" {
		t.Errorf("Picture() = %+v, want png image/png", p)
	}
	if !bytes.Equal(p.Data, png) {
		t.Errorf("Picture().Data = %v, want %v", p.Data, png)
	}
}

func TestReadFromExtendedFree(t *testing.T) {
	// The full detection path (ReadFrom) must also handle an extended-length
	// free atom preceding the tag tree.
	png := []byte{137, 80, 78, 71, 13, 10, 26, 10, 9, 9}
	file := bytes.Join([][]byte{
		ftypAtom(),
		freeAtom(),
		ilstWith(
			textEntry("\xa9nam", "Detected Title"),
			atom("covr", dataAtom(0, png)),
		),
	}, nil)

	m, err := ReadFrom(bytes.NewReader(file))
	if err != nil {
		t.Fatalf("ReadFrom: %v", err)
	}
	if got := m.Format(); got != MP4 {
		t.Errorf("Format() = %q, want %q", got, MP4)
	}
	if got := m.Title(); got != "Detected Title" {
		t.Errorf("Title() = %q, want %q", got, "Detected Title")
	}
	p := m.Picture()
	if p == nil || p.Ext != "png" || !bytes.Equal(p.Data, png) {
		t.Errorf("Picture() = %+v, want png artwork", p)
	}
}

// FuzzReadAtoms checks that malformed atom data never panics or allocates
// unboundedly; it may return an error or partial metadata.
func FuzzReadAtoms(f *testing.F) {
	f.Add(ftypAtom())
	f.Add(bytes.Join([][]byte{ftypAtom(), freeAtom(), ilstWith(textEntry("\xa9nam", "seed"))}, nil))
	f.Add([]byte{0, 0, 0, 0, 'f', 'r', 'e', 'e'})
	b := make([]byte, 16)
	binary.BigEndian.PutUint32(b[:4], 1)
	copy(b[4:8], "free")
	binary.BigEndian.PutUint64(b[8:16], ^uint64(0))
	f.Add(b)

	f.Fuzz(func(t *testing.T, data []byte) {
		_, _ = ReadAtoms(bytes.NewReader(data))
	})
}

func TestDeepNestingRejected(t *testing.T) {
	// Excessively nested containers must error instead of exhausting the stack.
	var b []byte = textEntry("\xa9nam", "deep")
	for i := 0; i < maxAtomDepth+5; i++ {
		b = atom("udta", b)
	}
	if _, err := readBytesOrFail(t, b); err == nil {
		t.Fatal("ReadAtoms: expected error for excessive nesting, got nil")
	}
}
