// Copyright 2015, David Howden
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package tag

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"sort"
	"strconv"
	"time"
)

// chapterOffsetNotSet is the value used in CHAP frames to indicate that a
// byte offset is not set (see http://id3.org/id3v2-chapters-1.0).
const chapterOffsetNotSet = 0xFFFFFFFF

// Chapter is a type which represents a single chapter parsed from an ID3v2
// CHAP frame (see http://id3.org/id3v2-chapters-1.0).
type Chapter struct {
	ID        string                 // Element ID of the chapter.
	StartTime time.Duration          // Start time of the chapter.
	EndTime   time.Duration          // End time of the chapter.
	Title     string                 // Title taken from an embedded TIT2 frame, if present.
	Frames    map[string]interface{} // Embedded (nested) frames of the CHAP frame.

	StartOffset    uint32 // Byte offset of the chapter start (only valid if HasStartOffset).
	EndOffset      uint32 // Byte offset of the chapter end (only valid if HasEndOffset).
	HasStartOffset bool   // True if StartOffset was set in the frame.
	HasEndOffset   bool   // True if EndOffset was set in the frame.
}

// String returns a string representation of the underlying Chapter instance.
func (c Chapter) String() string {
	return fmt.Sprintf("Chapter{ID: %v, Title: %v, %v-%v}", c.ID, c.Title, c.StartTime, c.EndTime)
}

// ChapterTOCEntry is a single ordered child reference of a ChapterTOC. Exactly
// one of Chapter and TOC is non-nil, depending on whether the referenced
// element ID belongs to a CHAP or a nested CTOC frame.
type ChapterTOCEntry struct {
	ID      string      // Element ID of the referenced chapter or table of contents.
	Chapter *Chapter    // Set when the entry references a CHAP frame.
	TOC     *ChapterTOC // Set when the entry references a nested CTOC frame.
}

// ChapterTOC is a type which represents a table of contents parsed from an
// ID3v2 CTOC frame (see http://id3.org/id3v2-chapters-1.0). Entries holds the
// resolved child references in the order they were declared.
type ChapterTOC struct {
	ID       string                 // Element ID of the table of contents.
	TopLevel bool                   // True if this TOC is flagged as a top-level TOC.
	Ordered  bool                   // True if the entries are meant to be played in order.
	Entries  []ChapterTOCEntry      // Resolved child chapters and tables of contents, in order.
	Frames   map[string]interface{} // Embedded (nested) frames of the CTOC frame.

	childIDs []string // unresolved child element IDs, as read from the frame
}

// ChapterMetadata is an interface implemented by Metadata values which expose
// chapter information (ID3v2 CHAP/CTOC frames).
type ChapterMetadata interface {
	Metadata

	// Chapters returns the chapter timeline: all chapters sorted by start time.
	Chapters() []*Chapter

	// ChapterTOC returns the top-level tables of contents. Each ChapterTOC
	// holds its child chapters (and nested tables of contents) in order.
	ChapterTOC() []*ChapterTOC
}

// readCHAPFrame parses the body of a CHAP frame:
//
//	Element ID    <text string> $00
//	Start time    $xx xx xx xx  (milliseconds)
//	End time      $xx xx xx xx  (milliseconds)
//	Start offset  $xx xx xx xx  (byte offset, or 0xFFFFFFFF if unset)
//	End offset    $xx xx xx xx  (byte offset, or 0xFFFFFFFF if unset)
//	<optional embedded sub-frames>
func readCHAPFrame(b []byte, version Format) (*Chapter, error) {
	id, b, err := readElementID(b, "CHAP")
	if err != nil {
		return nil, err
	}

	if len(b) < 16 {
		return nil, fmt.Errorf("CHAP frame %q truncated: expected 16 bytes of time/offset data, got %d", id, len(b))
	}

	c := &Chapter{
		ID:        id,
		StartTime: time.Duration(binary.BigEndian.Uint32(b[0:4])) * time.Millisecond,
		EndTime:   time.Duration(binary.BigEndian.Uint32(b[4:8])) * time.Millisecond,
	}
	if so := binary.BigEndian.Uint32(b[8:12]); so != chapterOffsetNotSet {
		c.StartOffset = so
		c.HasStartOffset = true
	}
	if eo := binary.BigEndian.Uint32(b[12:16]); eo != chapterOffsetNotSet {
		c.EndOffset = eo
		c.HasEndOffset = true
	}

	frames, err := readID3v2NestedFrames(b[16:], version)
	if err != nil {
		return nil, fmt.Errorf("CHAP frame %q: %v", id, err)
	}
	c.Frames = frames
	if t, ok := frames["TIT2"].(string); ok {
		c.Title = t
	}
	return c, nil
}

// readCTOCFrame parses the body of a CTOC frame:
//
//	Element ID        <text string> $00
//	Flags             %000000ab  (a: top-level, b: ordered)
//	Entry count       $xx
//	Child element IDs <text string> $00  (repeated Entry count times)
//	<optional embedded sub-frames>
func readCTOCFrame(b []byte, version Format) (*ChapterTOC, error) {
	id, b, err := readElementID(b, "CTOC")
	if err != nil {
		return nil, err
	}

	if len(b) < 2 {
		return nil, fmt.Errorf("CTOC frame %q truncated: expected flags and entry count, got %d bytes", id, len(b))
	}
	flags := b[0]
	count := int(b[1])
	b = b[2:]

	toc := &ChapterTOC{
		ID:       id,
		TopLevel: flags&0x02 != 0,
		Ordered:  flags&0x01 != 0,
	}

	for i := 0; i < count; i++ {
		idx := bytes.IndexByte(b, 0)
		if idx < 0 {
			return nil, fmt.Errorf("CTOC frame %q truncated: expected %d child element IDs, found %d", id, count, i)
		}
		childID := string(b[:idx])
		if childID == "" {
			return nil, fmt.Errorf("CTOC frame %q has an empty child element ID", id)
		}
		toc.childIDs = append(toc.childIDs, childID)
		b = b[idx+1:]
	}

	frames, err := readID3v2NestedFrames(b, version)
	if err != nil {
		return nil, fmt.Errorf("CTOC frame %q: %v", id, err)
	}
	toc.Frames = frames
	return toc, nil
}

// readElementID reads a null-terminated, non-empty element ID from the front
// of a CHAP/CTOC frame body.
func readElementID(b []byte, frame string) (string, []byte, error) {
	idx := bytes.IndexByte(b, 0)
	if idx < 0 {
		return "", nil, fmt.Errorf("%s frame truncated: missing element ID terminator", frame)
	}
	id := string(b[:idx])
	if id == "" {
		return "", nil, fmt.Errorf("%s frame has an empty element ID", frame)
	}
	return id, b[idx+1:], nil
}

// readID3v2NestedFrames parses the embedded sub-frames of a CHAP or CTOC frame.
// Nested frames use the same frame header format as the enclosing tag version.
func readID3v2NestedFrames(b []byte, version Format) (map[string]interface{}, error) {
	result := make(map[string]interface{})
	r := bytes.NewReader(b)

	for r.Len() > 0 {
		var name string
		var size uint
		var err error

		switch version {
		case ID3v2_3:
			name, size, _, err = readID3v2_3FrameHeader(r)
			if err == nil {
				_, err = readID3v23FrameFlags(r)
			}
		case ID3v2_4:
			name, size, _, err = readID3v2_4FrameHeader(r)
			if err == nil {
				_, err = readID3v24FrameFlags(r)
			}
		default:
			return nil, fmt.Errorf("nested frames not supported for %v", version)
		}
		if err != nil {
			return nil, fmt.Errorf("truncated nested frame header: %v", err)
		}

		if size == 0 {
			// padding
			break
		}

		if uint64(size) > uint64(r.Len()) {
			return nil, fmt.Errorf("truncated nested frame %q: size %d exceeds %d remaining bytes", name, size, r.Len())
		}

		data, err := readBytes(r, size)
		if err != nil {
			return nil, fmt.Errorf("truncated nested frame %q: %v", name, err)
		}

		v, err := parseID3v2FrameValue(name, data, version)
		if err != nil {
			return nil, err
		}
		result[uniqueFrameName(result, name)] = v
	}
	return result, nil
}

// uniqueFrameName returns name, or name suffixed with "_N" if name is already
// present in result (there can be multiple frames with the same name).
func uniqueFrameName(result map[string]interface{}, name string) string {
	rawName := name
	if _, ok := result[rawName]; ok {
		for i := 0; ok; i++ {
			rawName = name + "_" + strconv.Itoa(i)
			_, ok = result[rawName]
		}
	}
	return rawName
}

// buildChapterIndex collects the parsed CHAP and CTOC frames, resolves the
// CTOC child element IDs into an ordered hierarchy and returns the chapter
// timeline (sorted by start time) along with the top-level tables of contents.
//
// Duplicate element IDs, references to unknown element IDs and cyclic tables
// of contents are reported as errors.
func buildChapterIndex(frames map[string]interface{}) ([]*Chapter, []*ChapterTOC, error) {
	chaptersByID := make(map[string]*Chapter)
	tocsByID := make(map[string]*ChapterTOC)

	for _, v := range frames {
		switch t := v.(type) {
		case *Chapter:
			if _, ok := chaptersByID[t.ID]; ok {
				return nil, nil, fmt.Errorf("duplicate chapter element ID %q", t.ID)
			}
			chaptersByID[t.ID] = t
		case *ChapterTOC:
			if _, ok := tocsByID[t.ID]; ok {
				return nil, nil, fmt.Errorf("duplicate table of contents element ID %q", t.ID)
			}
			tocsByID[t.ID] = t
		}
	}

	if len(chaptersByID) == 0 && len(tocsByID) == 0 {
		return nil, nil, nil
	}

	// Resolve the child element IDs of each TOC against the parsed chapters
	// and tables of contents.
	referenced := make(map[string]bool) // TOC element IDs referenced by another TOC
	for _, toc := range tocsByID {
		for _, childID := range toc.childIDs {
			if c, ok := chaptersByID[childID]; ok {
				toc.Entries = append(toc.Entries, ChapterTOCEntry{ID: childID, Chapter: c})
				continue
			}
			if child, ok := tocsByID[childID]; ok {
				toc.Entries = append(toc.Entries, ChapterTOCEntry{ID: childID, TOC: child})
				referenced[childID] = true
				continue
			}
			return nil, nil, fmt.Errorf("table of contents %q references unknown element ID %q", toc.ID, childID)
		}
	}

	// Detect cycles in the table of contents graph.
	if err := checkTOCCycles(tocsByID); err != nil {
		return nil, nil, err
	}

	// Top-level tables of contents are the roots of the hierarchy. If no TOC
	// is flagged as top-level, fall back to the TOCs not referenced by any
	// other TOC.
	var roots []*ChapterTOC
	for _, toc := range tocsByID {
		if toc.TopLevel {
			roots = append(roots, toc)
		}
	}
	if len(roots) == 0 {
		for id, toc := range tocsByID {
			if !referenced[id] {
				roots = append(roots, toc)
			}
		}
	}
	sort.Slice(roots, func(i, j int) bool { return roots[i].ID < roots[j].ID })

	chapters := make([]*Chapter, 0, len(chaptersByID))
	for _, c := range chaptersByID {
		chapters = append(chapters, c)
	}
	sort.Slice(chapters, func(i, j int) bool {
		if chapters[i].StartTime != chapters[j].StartTime {
			return chapters[i].StartTime < chapters[j].StartTime
		}
		return chapters[i].ID < chapters[j].ID
	})

	return chapters, roots, nil
}

// checkTOCCycles reports an error if the graph of CTOC frames contains a cycle.
func checkTOCCycles(tocsByID map[string]*ChapterTOC) error {
	const (
		unvisited = 0
		visiting  = 1
		visited   = 2
	)
	state := make(map[string]int, len(tocsByID))

	var visit func(t *ChapterTOC) error
	visit = func(t *ChapterTOC) error {
		switch state[t.ID] {
		case visiting:
			return fmt.Errorf("cyclic table of contents involving element ID %q", t.ID)
		case visited:
			return nil
		}
		state[t.ID] = visiting
		for _, e := range t.Entries {
			if e.TOC != nil {
				if err := visit(e.TOC); err != nil {
					return err
				}
			}
		}
		state[t.ID] = visited
		return nil
	}

	for _, toc := range tocsByID {
		if err := visit(toc); err != nil {
			return err
		}
	}
	return nil
}
