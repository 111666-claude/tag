// Copyright 2015, David Howden
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package tag

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"strconv"
	"strings"
)

var atomTypes = map[int]string{
	0:  "implicit", // automatic based on atom name
	1:  "text",
	13: "jpeg",
	14: "png",
	21: "uint8",
}

// NB: atoms does not include "----", this is handled separately
var atoms = atomNames(map[string]string{
	"\xa9alb": "album",
	"\xa9art": "artist",
	"\xa9ART": "artist",
	"aART":    "album_artist",
	"\xa9day": "year",
	"\xa9nam": "title",
	"\xa9gen": "genre",
	"trkn":    "track",
	"\xa9wrt": "composer",
	"\xa9too": "encoder",
	"cprt":    "copyright",
	"covr":    "picture",
	"\xa9grp": "grouping",
	"keyw":    "keyword",
	"\xa9lyr": "lyrics",
	"\xa9cmt": "comment",
	"tmpo":    "tempo",
	"cpil":    "compilation",
	"disk":    "disc",
})

var means = map[string]bool{
	"com.apple.iTunes":          true,
	"com.mixedinkey.mixedinkey": true,
	"com.serato.dj":             true,
}

// Detect PNG image if "implicit" class is used
var pngHeader = []byte{137, 80, 78, 71, 13, 10, 26, 10}

type atomNames map[string]string

func (f atomNames) Name(n string) []string {
	res := make([]string, 1)
	for k, v := range f {
		if v == n {
			res = append(res, k)
		}
	}
	return res
}

// metadataMP4 is the implementation of Metadata for MP4 tag (atom) data.
type metadataMP4 struct {
	fileType FileType
	data     map[string]interface{}
}

// ReadAtoms reads MP4 metadata atoms from the io.ReadSeeker into a Metadata, returning
// non-nil error if there was a problem.
func ReadAtoms(r io.ReadSeeker) (Metadata, error) {
	m := metadataMP4{
		data:     make(map[string]interface{}),
		fileType: UnknownFileType,
	}
	err := m.readAtoms(r)
	return m, err
}

const (
	// atomHeaderSize is the size of a regular (32-bit) atom header.
	atomHeaderSize = 8
	// extendedAtomHeaderSize is the size of an atom header with a 64-bit size.
	extendedAtomHeaderSize = 16
	// maxAtomDepth is the maximum nesting of known container atoms that we will
	// follow. This prevents stack exhaustion on maliciously nested input.
	maxAtomDepth = 100
	// maxAtomDataSize is the maximum payload size that we will read into memory
	// for a single tag atom. Larger atoms are rejected instead of allocated.
	maxAtomDataSize = 64 << 20 // 64MB
)

// readAtoms reads the atoms in the range starting at the current offset and
// ending at the end of the underlying reader.
func (m metadataMP4) readAtoms(r io.ReadSeeker) error {
	start, err := r.Seek(0, io.SeekCurrent)
	if err != nil {
		return fmt.Errorf("mp4: determine start offset: %v", err)
	}
	end, err := r.Seek(0, io.SeekEnd)
	if err != nil {
		return fmt.Errorf("mp4: determine end offset: %v", err)
	}
	if end < start {
		return fmt.Errorf("mp4: invalid range: end offset %d before start offset %d", end, start)
	}
	if _, err := r.Seek(start, io.SeekStart); err != nil {
		return fmt.Errorf("mp4: restore offset %d: %v", start, err)
	}
	return m.readAtomRange(r, start, end, 0)
}

// readAtomRange reads the atoms that exactly fill the byte range [start, end).
// Each recursion is confined to the range of its parent container, so a nested
// atom can never read past its parent's boundary.
func (m metadataMP4) readAtomRange(r io.ReadSeeker, start, end int64, depth int) error {
	if depth > maxAtomDepth {
		return fmt.Errorf("mp4: atom nesting at offset %d exceeds the maximum depth of %d", start, maxAtomDepth)
	}

	pos := start
	for pos < end {
		if end-pos < atomHeaderSize {
			return fmt.Errorf("mp4: %d trailing byte(s) at offset %d: incomplete atom header", end-pos, pos)
		}

		name, payloadSize, headerSize, err := readAtomHeader(r, pos, end, depth == 0)
		if err != nil {
			return err
		}
		next := pos + headerSize + payloadSize

		switch name {
		case "moov", "udta", "ilst":
			if err := m.readAtomRange(r, pos+headerSize, next, depth+1); err != nil {
				return err
			}

		case "meta":
			// next_item_id (int32) precedes the child atoms.
			bodyStart := pos + headerSize
			if next-bodyStart < 4 {
				return fmt.Errorf("mp4: meta atom at offset %d: payload of %d byte(s) is too short for version/flags", pos, next-bodyStart)
			}
			if err := m.readAtomRange(r, bodyStart+4, next, depth+1); err != nil {
				return err
			}

		case "----":
			if payloadSize > maxAtomDataSize {
				return fmt.Errorf("mp4: ---- atom at offset %d: payload size %d exceeds the maximum of %d bytes", pos, payloadSize, maxAtomDataSize)
			}
			customName, data, err := readCustomAtom(r, pos+headerSize, next)
			if err != nil {
				return err
			}
			if customName != "----" {
				if err := m.readAtomData(r, customName, 0, data); err != nil {
					return fmt.Errorf("mp4: atom %q at offset %d: %v", customName, pos, err)
				}
			}

		default:
			if _, ok := atoms[name]; !ok {
				// Unknown atom: skip its payload without reading it.
				break
			}
			if payloadSize > maxAtomDataSize {
				return fmt.Errorf("mp4: atom %q at offset %d: payload size %d exceeds the maximum of %d bytes", name, pos, payloadSize, maxAtomDataSize)
			}
			if err := m.readAtomData(r, name, payloadSize, nil); err != nil {
				return fmt.Errorf("mp4: atom %q at offset %d: %v", name, pos, err)
			}
		}

		// Always resume from the end of this atom, regardless of how much of it
		// the handlers above consumed.
		if _, err := r.Seek(next, io.SeekStart); err != nil {
			return fmt.Errorf("mp4: seek to offset %d after atom %q: %v", next, name, err)
		}
		pos = next
	}

	return nil
}

func (m metadataMP4) readAtomData(r io.ReadSeeker, name string, size int64, processedData []string) error {
	var b []byte
	var err error
	var contentType string
	if len(processedData) > 0 {
		b = []byte(strings.Join(processedData, ";")) // add delimiter if multiple data fields
		contentType = "text"
	} else {
		if size > maxAtomDataSize {
			return fmt.Errorf("payload size %d exceeds the maximum of %d bytes", size, maxAtomDataSize)
		}
		// read the data
		b, err = readBytes(r, uint(size))
		if err != nil {
			return err
		}
		if len(b) < 8 {
			return fmt.Errorf("invalid encoding: expected at least %d bytes, got %d", 8, len(b))
		}

		// "data" + size (4 bytes each)
		b = b[8:]

		if len(b) < 4 {
			return fmt.Errorf("invalid encoding: expected at least %d bytes, for class, got %d", 4, len(b))
		}
		class := getInt(b[1:4])
		var ok bool
		contentType, ok = atomTypes[class]
		if !ok {
			return fmt.Errorf("invalid content type: %v (%x) (%x)", class, b[1:4], b)
		}

		// 4: atom version (1 byte) + atom flags (3 bytes)
		// 4: NULL (usually locale indicator)
		if len(b) < 8 {
			return fmt.Errorf("invalid encoding: expected at least %d bytes, for atom version and flags, got %d", 8, len(b))
		}
		b = b[8:]
	}

	if name == "trkn" || name == "disk" {
		if len(b) < 6 {
			return fmt.Errorf("invalid encoding: expected at least %d bytes, for track and disk numbers, got %d", 6, len(b))
		}

		m.data[name] = int(b[3])
		m.data[name+"_count"] = int(b[5])
		return nil
	}

	if contentType == "implicit" {
		if name == "covr" {
			if bytes.HasPrefix(b, pngHeader) {
				contentType = "png"
			}
			// TODO(dhowden): Detect JPEG formats too (harder).
		}
	}

	var data interface{}
	switch contentType {
	case "implicit":
		if _, ok := atoms[name]; ok {
			return fmt.Errorf("unhandled implicit content type for required atom: %q", name)
		}
		return nil

	case "text":
		data = string(b)

	case "uint8":
		if len(b) < 1 {
			return fmt.Errorf("invalid encoding: expected at least %d bytes, for integer tag data, got %d", 1, len(b))
		}
		data = getInt(b[:1])

	case "jpeg", "png":
		data = &Picture{
			Ext:      contentType,
			MIMEType: "image/" + contentType,
			Data:     b,
		}
	}
	m.data[name] = data

	return nil
}

// readAtomHeader reads and validates the header of the atom that starts at
// pos. The atom and its payload must fit entirely within [pos, end). It
// returns the atom name, the payload size (excluding the header) and the
// header size (8 for a regular atom, 16 for an atom with a 64-bit size).
//
// A size of zero means that the atom extends to the end of the file. That is
// only legal for a top-level atom, so allowZeroSize must only be set when
// reading the top-level range.
func readAtomHeader(r io.ReadSeeker, pos, end int64, allowZeroSize bool) (name string, payloadSize, headerSize int64, err error) {
	remaining := end - pos
	if pos < 0 || remaining < atomHeaderSize {
		return "", 0, 0, fmt.Errorf("mp4: atom at offset %d: only %d byte(s) available, need at least %d for a header", pos, remaining, atomHeaderSize)
	}

	if _, err = r.Seek(pos, io.SeekStart); err != nil {
		return "", 0, 0, fmt.Errorf("mp4: seek to atom offset %d: %v", pos, err)
	}
	var b [atomHeaderSize]byte
	if _, err = io.ReadFull(r, b[:]); err != nil {
		return "", 0, 0, fmt.Errorf("mp4: read atom header at offset %d: %v", pos, err)
	}
	name = string(b[4:])
	size := binary.BigEndian.Uint32(b[:4])

	switch size {
	case 0:
		if !allowZeroSize {
			return "", 0, 0, fmt.Errorf("mp4: atom %q at offset %d: zero size is only allowed for a top-level atom extending to end of file", name, pos)
		}
		return name, remaining - atomHeaderSize, atomHeaderSize, nil

	case 1:
		// Extended length: the real 64-bit size follows the regular header.
		if remaining < extendedAtomHeaderSize {
			return "", 0, 0, fmt.Errorf("mp4: atom %q at offset %d: only %d byte(s) available, need %d for an extended header", name, pos, remaining, extendedAtomHeaderSize)
		}
		var ext [8]byte
		if _, err = io.ReadFull(r, ext[:]); err != nil {
			return "", 0, 0, fmt.Errorf("mp4: read extended size of atom %q at offset %d: %v", name, pos, err)
		}
		extSize := binary.BigEndian.Uint64(ext[:])
		if extSize < extendedAtomHeaderSize {
			return "", 0, 0, fmt.Errorf("mp4: atom %q at offset %d: invalid extended size %d (minimum %d)", name, pos, extSize, extendedAtomHeaderSize)
		}
		// Compare against the remaining range before converting to int64, so a
		// huge size cannot overflow or wrap around.
		if extSize > uint64(remaining) {
			return "", 0, 0, fmt.Errorf("mp4: atom %q at offset %d: extended size %d extends %d byte(s) past the end of its parent (offset %d)", name, pos, extSize, extSize-uint64(remaining), end)
		}
		return name, int64(extSize) - extendedAtomHeaderSize, extendedAtomHeaderSize, nil

	default:
		if size < atomHeaderSize {
			return "", 0, 0, fmt.Errorf("mp4: atom %q at offset %d: invalid size %d (minimum %d)", name, pos, size, atomHeaderSize)
		}
		if int64(size) > remaining {
			return "", 0, 0, fmt.Errorf("mp4: atom %q at offset %d: size %d extends %d byte(s) past the end of its parent (offset %d)", name, pos, size, int64(size)-remaining, end)
		}
		return name, int64(size) - atomHeaderSize, atomHeaderSize, nil
	}
}

// Generic atom.
// Should have 3 sub atoms : mean, name and data.
// We check that mean is "com.apple.iTunes" or others and we use the subname as
// the name, and move to the data atom.
// Data atom could have multiple data values, each with a header.
// If anything goes wrong, we return an error identifying the offending atom.
// The sub atoms must fit within the range [start, end) belonging to the ----
// atom; unknown sub atoms are skipped.
func readCustomAtom(r io.ReadSeeker, start, end int64) (_ string, data []string, _ error) {
	subNames := make(map[string]string)

	for pos := start; pos < end; {
		if end-pos < atomHeaderSize {
			return "", nil, fmt.Errorf("mp4: ---- sub-atom at offset %d: only %d byte(s) available, need at least %d for a header", pos, end-pos, atomHeaderSize)
		}

		subName, subSize, headerSize, err := readAtomHeader(r, pos, end, false)
		if err != nil {
			return "", nil, err
		}
		next := pos + headerSize + subSize

		switch subName {
		case "mean", "name", "data":
			if subSize > maxAtomDataSize {
				return "", nil, fmt.Errorf("mp4: ---- sub-atom %q at offset %d: payload size %d exceeds the maximum of %d bytes", subName, pos, subSize, maxAtomDataSize)
			}
			b, err := readBytes(r, uint(subSize))
			if err != nil {
				return "", nil, fmt.Errorf("mp4: read ---- sub-atom %q at offset %d: %v", subName, pos, err)
			}
			if len(b) < 4 {
				return "", nil, fmt.Errorf("mp4: ---- sub-atom %q at offset %d: payload of %d byte(s) is too short for version/flags", subName, pos, len(b))
			}
			if subName == "data" {
				data = append(data, string(b[4:]))
			} else {
				subNames[subName] = string(b[4:])
			}
		}

		// Unknown sub atoms are skipped, but always resume at the end of the
		// sub atom so that its range is consumed exactly once.
		if _, err := r.Seek(next, io.SeekStart); err != nil {
			return "", nil, fmt.Errorf("mp4: seek to offset %d after ---- sub-atom %q: %v", next, subName, err)
		}
		pos = next
	}

	if !means[subNames["mean"]] || subNames["name"] == "" || len(data) == 0 {
		return "----", nil, nil
	}

	return subNames["name"], data, nil
}

func (metadataMP4) Format() Format       { return MP4 }
func (m metadataMP4) FileType() FileType { return m.fileType }

func (m metadataMP4) Raw() map[string]interface{} { return m.data }

func (m metadataMP4) getString(n []string) string {
	for _, k := range n {
		if x, ok := m.data[k]; ok {
			return x.(string)
		}
	}
	return ""
}

func (m metadataMP4) getInt(n []string) int {
	for _, k := range n {
		if x, ok := m.data[k]; ok {
			return x.(int)
		}
	}
	return 0
}

func (m metadataMP4) Title() string {
	return m.getString(atoms.Name("title"))
}

func (m metadataMP4) Artist() string {
	return m.getString(atoms.Name("artist"))
}

func (m metadataMP4) Album() string {
	return m.getString(atoms.Name("album"))
}

func (m metadataMP4) AlbumArtist() string {
	return m.getString(atoms.Name("album_artist"))
}

func (m metadataMP4) Composer() string {
	return m.getString(atoms.Name("composer"))
}

func (m metadataMP4) Genre() string {
	return m.getString(atoms.Name("genre"))
}

func (m metadataMP4) Year() int {
	date := m.getString(atoms.Name("year"))
	if len(date) >= 4 {
		year, _ := strconv.Atoi(date[:4])
		return year
	}
	return 0
}

func (m metadataMP4) Track() (int, int) {
	x := m.getInt([]string{"trkn"})
	if n, ok := m.data["trkn_count"]; ok {
		return x, n.(int)
	}
	return x, 0
}

func (m metadataMP4) Disc() (int, int) {
	x := m.getInt([]string{"disk"})
	if n, ok := m.data["disk_count"]; ok {
		return x, n.(int)
	}
	return x, 0
}

func (m metadataMP4) Lyrics() string {
	t, ok := m.data["\xa9lyr"]
	if !ok {
		return ""
	}
	return t.(string)
}

func (m metadataMP4) Comment() string {
	t, ok := m.data["\xa9cmt"]
	if !ok {
		return ""
	}
	return t.(string)
}

func (m metadataMP4) Picture() *Picture {
	v, ok := m.data["covr"]
	if !ok {
		return nil
	}
	p, _ := v.(*Picture)
	return p
}
