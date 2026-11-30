// Copyright 2015, David Howden
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package tag

import (
	"bytes"
	"encoding/binary"
	"testing"
)

// mp4Atom builds a fixed MP4 atom with the given name and payload.
func mp4Atom(name string, payload ...[]byte) []byte {
	body := bytes.Join(payload, nil)
	b := make([]byte, 8, 8+len(body))
	binary.BigEndian.PutUint32(b[:4], uint32(8+len(body)))
	copy(b[4:8], name)
	return append(b, body...)
}

// mp4DataAtom builds a "data" sub-atom with the given class (type) and payload.
func mp4DataAtom(class int, data []byte) []byte {
	header := []byte{
		0,                 // version
		byte(class >> 16), // class (3 bytes)
		byte(class >> 8),
		byte(class),
		0, 0, 0, 0, // locale
	}
	return mp4Atom("data", header, data)
}

// mp4TagsFile builds a minimal MP4 file containing the given ilst atoms.
func mp4TagsFile(ilstAtoms ...[]byte) []byte {
	ilst := mp4Atom("ilst", ilstAtoms...)
	meta := mp4Atom("meta", []byte{0, 0, 0, 0}, ilst)
	udta := mp4Atom("udta", meta)
	moov := mp4Atom("moov", udta)
	ftyp := mp4Atom("ftyp", []byte("M4A \x00\x00\x00\x00M4A mp42"))
	return bytes.Join([][]byte{ftyp, moov}, nil)
}

var (
	testJPEG = append([]byte{0xFF, 0xD8, 0xFF, 0xE0}, []byte("jpeg payload")...)
	testPNG  = append(append([]byte{}, pngHeader...), []byte("png payload")...)
)

// Atom classes used in the samples below (see atomTypes).
const (
	atomImplicit = covrClassImplicit
	atomText     = 1
	atomJPEG     = covrClassJPEG
	atomPNG      = covrClassPNG
)

func readTestMP4(t *testing.T, b []byte) Metadata {
	t.Helper()
	m, err := ReadFrom(bytes.NewReader(b))
	if err != nil {
		t.Fatalf("ReadFrom: %v", err)
	}
	return m
}

func checkPicture(t *testing.T, p *Picture, ext, mime string, data []byte) {
	t.Helper()
	if p == nil {
		t.Fatalf("nil picture, want ext %q", ext)
	}
	if p.Ext != ext {
		t.Errorf("Ext = %q, want %q", p.Ext, ext)
	}
	if p.MIMEType != mime {
		t.Errorf("MIMEType = %q, want %q", p.MIMEType, mime)
	}
	if !bytes.Equal(p.Data, data) {
		t.Errorf("Data = %v, want %v", p.Data, data)
	}
}

func TestMP4SinglePicture(t *testing.T) {
	title := mp4Atom("\xa9nam", mp4DataAtom(atomText, []byte("A Title")))
	file := mp4TagsFile(
		mp4Atom("covr", mp4DataAtom(atomJPEG, testJPEG)),
		title,
	)

	m := readTestMP4(t, file)

	pics := m.Pictures()
	if len(pics) != 1 {
		t.Fatalf("Pictures() returned %d pictures, want 1", len(pics))
	}
	checkPicture(t, pics[0], "jpeg", "image/jpeg", testJPEG)

	// Legacy interface must return the same, first picture.
	if m.Picture() != pics[0] {
		t.Errorf("Picture() = %v, want the first entry of Pictures()", m.Picture())
	}
	if raw, ok := m.Raw()["covr"].(*Picture); !ok || raw != pics[0] {
		t.Errorf("Raw()[covr] = %v, want the first picture", m.Raw()["covr"])
	}
	if got := m.Title(); got != "A Title" {
		t.Errorf("Title() = %q, want %q", got, "A Title")
	}
}

func TestMP4MultiplePicturesMixedFormats(t *testing.T) {
	// Two pictures of different formats, plus an implicit-class picture, all
	// inside a single covr atom, in a fixed order.
	impJPEG := append([]byte{0xFF, 0xD8, 0xFF, 0xDB}, []byte("implicit jpeg")...)
	file := mp4TagsFile(
		mp4Atom("covr",
			mp4DataAtom(atomJPEG, testJPEG),
			mp4DataAtom(atomPNG, testPNG),
			mp4DataAtom(atomImplicit, impJPEG),
		),
	)

	m := readTestMP4(t, file)

	pics := m.Pictures()
	if len(pics) != 3 {
		t.Fatalf("Pictures() returned %d pictures, want 3", len(pics))
	}
	checkPicture(t, pics[0], "jpeg", "image/jpeg", testJPEG)
	checkPicture(t, pics[1], "png", "image/png", testPNG)
	checkPicture(t, pics[2], "jpeg", "image/jpeg", impJPEG)

	if m.Picture() != pics[0] {
		t.Errorf("Picture() = %v, want the first picture", m.Picture())
	}
}

func TestMP4MultiplePicturesOrderAcrossAtoms(t *testing.T) {
	// Pictures spread over separate covr atoms must also stay in file order.
	file := mp4TagsFile(
		mp4Atom("covr", mp4DataAtom(atomPNG, testPNG)),
		mp4Atom("covr", mp4DataAtom(atomJPEG, testJPEG)),
	)

	m := readTestMP4(t, file)

	pics := m.Pictures()
	if len(pics) != 2 {
		t.Fatalf("Pictures() returned %d pictures, want 2", len(pics))
	}
	checkPicture(t, pics[0], "png", "image/png", testPNG)
	checkPicture(t, pics[1], "jpeg", "image/jpeg", testJPEG)
	if m.Picture() != pics[0] {
		t.Errorf("Picture() = %v, want the first picture", m.Picture())
	}
}

func TestMP4NoPictures(t *testing.T) {
	file := mp4TagsFile(
		mp4Atom("\xa9nam", mp4DataAtom(atomText, []byte("A Title"))),
	)

	m := readTestMP4(t, file)

	if got := m.Pictures(); got != nil {
		t.Errorf("Pictures() = %v, want nil", got)
	}
	if got := m.Picture(); got != nil {
		t.Errorf("Picture() = %v, want nil", got)
	}
}

func TestMP4UnknownPictureType(t *testing.T) {
	// An unknown class is skipped, but must not break the rest of the tags.
	file := mp4TagsFile(
		mp4Atom("covr", mp4DataAtom(99, []byte("not an image"))),
		mp4Atom("\xa9nam", mp4DataAtom(atomText, []byte("A Title"))),
	)

	m := readTestMP4(t, file)

	if got := m.Pictures(); got != nil {
		t.Errorf("Pictures() = %v, want nil for an unknown picture type", got)
	}
	if got := m.Picture(); got != nil {
		t.Errorf("Picture() = %v, want nil for an unknown picture type", got)
	}
	if got := m.Title(); got != "A Title" {
		t.Errorf("Title() = %q, want %q", got, "A Title")
	}
}

func TestMP4PictureSubAtomsOutOfBounds(t *testing.T) {
	// A data sub-atom whose declared size runs past the end of the covr
	// payload, and a second sub-atom that is truncated. Neither may
	// consume or hide the atoms which follow the covr atom.
	bad := make([]byte, 16)
	binary.BigEndian.PutUint32(bad[:4], 1024) // claims far more than available
	copy(bad[4:8], "data")
	badClass := mp4DataAtom(atomJPEG, testJPEG)
	truncated := badClass[:12] // header only, payload cut short

	file := mp4TagsFile(
		mp4Atom("covr", bad, truncated),
		mp4Atom("\xa9nam", mp4DataAtom(atomText, []byte("A Title"))),
		mp4Atom("\xa9alb", mp4DataAtom(atomText, []byte("An Album"))),
	)

	m := readTestMP4(t, file)

	if got := m.Pictures(); got != nil {
		t.Errorf("Pictures() = %v, want nil for out-of-bounds/truncated sub-atoms", got)
	}
	if got := m.Title(); got != "A Title" {
		t.Errorf("Title() = %q, want %q (following atom was swallowed)", got, "A Title")
	}
	if got := m.Album(); got != "An Album" {
		t.Errorf("Album() = %q, want %q (following atom was swallowed)", got, "An Album")
	}
}

func TestMP4PicturePartialTruncationKeepsValidPictures(t *testing.T) {
	// A valid picture followed by a truncated sub-atom: the valid picture is
	// kept, and later atoms are still read.
	truncated := mp4DataAtom(atomPNG, testPNG)
	truncated = truncated[:len(truncated)-4]

	file := mp4TagsFile(
		mp4Atom("covr",
			mp4DataAtom(atomJPEG, testJPEG),
			truncated,
		),
		mp4Atom("\xa9nam", mp4DataAtom(atomText, []byte("A Title"))),
	)

	m := readTestMP4(t, file)

	pics := m.Pictures()
	if len(pics) != 1 {
		t.Fatalf("Pictures() returned %d pictures, want 1", len(pics))
	}
	checkPicture(t, pics[0], "jpeg", "image/jpeg", testJPEG)
	if got := m.Title(); got != "A Title" {
		t.Errorf("Title() = %q, want %q", got, "A Title")
	}
}

// literalMP4 is a fixed, hand-written MP4 file (no helpers are used to build
// it) whose covr atom holds one JPEG and one PNG picture in that order,
// followed by a title atom.
var literalMP4 = []byte{
	0x00, 0x00, 0x00, 0x18, 0x66, 0x74, 0x79, 0x70, 0x4d, 0x34, 0x41, 0x20,
	0x00, 0x00, 0x00, 0x00, 0x4d, 0x34, 0x41, 0x20, 0x6d, 0x70, 0x34, 0x32,
	0x00, 0x00, 0x00, 0x94, 0x6d, 0x6f, 0x6f, 0x76, 0x00, 0x00, 0x00, 0x8c,
	0x75, 0x64, 0x74, 0x61, 0x00, 0x00, 0x00, 0x84, 0x6d, 0x65, 0x74, 0x61,
	0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x78, 0x69, 0x6c, 0x73, 0x74,
	0x00, 0x00, 0x00, 0x4b, 0x63, 0x6f, 0x76, 0x72, 0x00, 0x00, 0x00, 0x20,
	0x64, 0x61, 0x74, 0x61, 0x00, 0x00, 0x00, 0x0d, 0x00, 0x00, 0x00, 0x00,
	0xff, 0xd8, 0xff, 0xe0, 0x4a, 0x50, 0x45, 0x47, 0x2d, 0x4c, 0x49, 0x54,
	0x45, 0x52, 0x41, 0x4c, 0x00, 0x00, 0x00, 0x23, 0x64, 0x61, 0x74, 0x61,
	0x00, 0x00, 0x00, 0x0e, 0x00, 0x00, 0x00, 0x00, 0x89, 0x50, 0x4e, 0x47,
	0x0d, 0x0a, 0x1a, 0x0a, 0x50, 0x4e, 0x47, 0x2d, 0x4c, 0x49, 0x54, 0x45,
	0x52, 0x41, 0x4c, 0x00, 0x00, 0x00, 0x25, 0xa9, 0x6e, 0x61, 0x6d, 0x00,
	0x00, 0x00, 0x1d, 0x64, 0x61, 0x74, 0x61, 0x00, 0x00, 0x00, 0x01, 0x00,
	0x00, 0x00, 0x00, 0x4c, 0x69, 0x74, 0x65, 0x72, 0x61, 0x6c, 0x20, 0x54,
	0x69, 0x74, 0x6c, 0x65,
}

var (
	literalJPEG = []byte{0xFF, 0xD8, 0xFF, 0xE0, 'J', 'P', 'E', 'G', '-', 'L', 'I', 'T', 'E', 'R', 'A', 'L'}
	literalPNG  = []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 'P', 'N', 'G', '-', 'L', 'I', 'T', 'E', 'R', 'A', 'L'}
)

func TestMP4LiteralSample(t *testing.T) {
	m := readTestMP4(t, literalMP4)

	if got := m.Format(); got != MP4 {
		t.Errorf("Format() = %v, want %v", got, MP4)
	}

	pics := m.Pictures()
	if len(pics) != 2 {
		t.Fatalf("Pictures() returned %d pictures, want 2", len(pics))
	}
	checkPicture(t, pics[0], "jpeg", "image/jpeg", literalJPEG)
	checkPicture(t, pics[1], "png", "image/png", literalPNG)

	if m.Picture() != pics[0] {
		t.Errorf("Picture() = %v, want the first picture", m.Picture())
	}
	if got := m.Title(); got != "Literal Title" {
		t.Errorf("Title() = %q, want %q", got, "Literal Title")
	}
}
