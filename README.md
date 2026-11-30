# MP3/MP4/OGG/FLAC metadata parsing library
[![Build Status](https://travis-ci.org/dhowden/tag.svg?branch=master)](https://travis-ci.org/dhowden/tag)
[![GoDoc](https://godoc.org/github.com/dhowden/tag?status.svg)](https://godoc.org/github.com/dhowden/tag)

This package provides MP3 (ID3v1,2.{2,3,4}) and MP4 (ACC, M4A, ALAC), OGG and FLAC metadata detection, parsing and artwork extraction.

Detect and parse tag metadata from an `io.ReadSeeker` (i.e. an `*os.File`):

```go
m, err := tag.ReadFrom(f)
if err != nil {
	log.Fatal(err)
}
log.Print(m.Format()) // The detected format.
log.Print(m.Title())  // The title of the track (see Metadata interface for more details).
```

Parsed metadata is exported via a single interface (giving a consistent API for all supported metadata formats).

```go
// Metadata is an interface which is used to describe metadata retrieved by this package.
type Metadata interface {
	Format() Format
	FileType() FileType

	Title() string
	Album() string
	Artist() string
	AlbumArtist() string
	Composer() string
	Genre() string
	Year() int

	Track() (int, int) // Number, Total
	Disc() (int, int) // Number, Total

	Picture() *Picture // Artwork
	Lyrics() string
	Comment() string

	Raw() map[string]interface{} // NB: raw tag names are not consistent across formats.
}
```

## FLAC CUE Sheet

FLAC files may carry a `CUESHEET` metadata block describing the track and index
layout of a whole-album stream (for example a live recording or a CD image).
These blocks are read-only and exposed separately from `Metadata`, via the
`CueSheetProvider` interface:

```go
m, err := tag.ReadFrom(f) // or tag.ReadFLACTags(f)
if err != nil {
	log.Fatal(err)
}
if cp, ok := m.(tag.CueSheetProvider); ok && cp.CueSheet() != nil {
	cs := cp.CueSheet()
	for _, t := range cs.Tracks {
		log.Printf("track %d at sample %d (ISRC %q)", t.Number, t.Offset, t.ISRC)
		for _, ix := range t.Indexes {
			log.Printf("  index %d: offset %d, absolute %d", ix.Number, ix.Offset, ix.AbsoluteOffset)
		}
	}
}
```

`tag.ReadFLACCueSheet(f)` returns just the cue sheet (or `tag.ErrNoCueSheet`).
Index offsets are relative to the track start; `AbsoluteOffset` is relative to
the start of the FLAC audio stream. Parsing is bounded by the block's declared
length, and malformed counts, reserved fields or truncated data are reported
with the offending block offset.

## Audio Data Checksum (SHA1)

This package also provides a metadata-invariant checksum for audio files: only the audio data is used to
construct the checksum.

[http://godoc.org/github.com/dhowden/tag#Sum](http://godoc.org/github.com/dhowden/tag#Sum)

## Tools

There are simple command-line tools which demonstrate basic tag extraction and summing:

```console
$ go get github.com/dhowden/tag/...
$ cd $GOPATH/bin
$ ./tag 11\ High\ Hopes.m4a
Metadata Format: MP4
Title: High Hopes
Album: The Division Bell
Artist: Pink Floyd
Composer: Abbey Road Recording Studios/David Gilmour/Polly Samson
Year: 1994
Track: 11 of 11
Disc: 1 of 1
Picture: Picture{Ext: jpeg, MIMEType: image/jpeg, Type: , Description: , Data.Size: 606109}

$ ./sum 11\ High\ Hopes.m4a
2ae208c5f00a1f21f5fac9b7f6e0b8e52c06da29
```
