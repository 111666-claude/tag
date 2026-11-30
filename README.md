# MP3/MP4/OGG/FLAC metadata parsing library
[![GoDoc](https://pkg.go.dev/badge/github.com/dhowden/tag)](https://pkg.go.dev/github.com/dhowden/tag)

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

## Merged ID3v1/ID3v2 tags

Many MP3 files carry both an ID3v2 tag at the start and an ID3v1 tag at the end.
`ReadFrom` only reads the first tag it finds, so an empty artist (or any other
missing field) in ID3v2 cannot be filled in from the older trailing tag.
`ReadMergedID3Tags` reads both versions and merges them field by field:

```go
m, err := tag.ReadMergedID3Tags(f) // requires an ID3v2 tag at the start
if err != nil {
	log.Fatal(err) // a corrupted ID3v2 tag is always reported, never masked
}

m.HasID3v1()          // false when the file has no trailing ID3v1 tag (not an error)
m.Artist()            // non-empty ID3v2 value wins, otherwise the ID3v1 value is used
m.Source(tag.FieldArtist) // tag.TagSourceV2, TagSourceV1, TagSourceBoth or TagSourceNone
m.Conflicts()         // fields whose two values differed (ID3v2 still wins)
```

Merge rules, applied per field:

- A non-empty ID3v2 value always wins; empty strings and zero numbers count as
  missing, so the ID3v1 value fills the gap.
- When both tags carry different usable values, the ID3v2 value is used and the
  field is listed by `Conflicts()`. Conflicts are data, not errors.
- A missing ID3v1 tag is fine; a missing or corrupted ID3v2 tag returns an
  error and never silently falls back to ID3v1.
- Fields that only exist in ID3v2 (album artist, composer, disc, lyrics,
  picture) are passed through unchanged. `ReadFrom` keeps its original
  behaviour.

## Audio Data Checksum (SHA1)

This package also provides a metadata-invariant checksum for audio files: only the audio data is used to
construct the checksum.

[https://pkg.go.dev/github.com/dhowden/tag#Sum](https://pkg.go.dev/github.com/dhowden/tag#Sum)

## Tools

There are simple command-line tools which demonstrate basic tag extraction and summing:

```console
$ go install github.com/dhowden/tag/cmd/tag@latest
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
