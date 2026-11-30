// Copyright 2015, David Howden
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package tag

import "testing"

func TestParseXofN(t *testing.T) {
	table := []struct {
		str  string
		x, n int
	}{
		{"", 0, 0},
		{"1", 1, 0},
		{"0/2", 0, 2},
		{"1/2", 1, 2},
		{"1 / 2", 1, 2},
		{"1/", 1, 0},
		{"/2", 0, 2},
	}

	for ii, tt := range table {
		gotX, gotN := parseXofN(tt.str)
		if gotX != tt.x || gotN != tt.n {
			t.Errorf("[%d] parseXofN(%v) = %d, %d, expected: %d, %d", ii, tt.str, gotX, gotN, tt.x, tt.n)
		}
	}
}

func TestID3v2Pictures(t *testing.T) {
	first := &Picture{Ext: "jpg", MIMEType: "image/jpeg", Data: []byte("first")}
	second := &Picture{Ext: "png", MIMEType: "image/png", Data: []byte("second")}
	third := &Picture{Ext: "jpg", MIMEType: "image/jpeg", Data: []byte("third")}

	m := metadataID3v2{
		header: &id3v2Header{Version: ID3v2_4},
		frames: map[string]interface{}{
			"APIC":   first,
			"APIC_0": second,
			"APIC_1": third,
			// Unrelated numbered frame must be ignored.
			"TIT2_0": "not a picture",
		},
	}

	if got := m.Picture(); got != first {
		t.Errorf("Picture() = %v, want the first picture", got)
	}

	pics := m.Pictures()
	if len(pics) != 3 {
		t.Fatalf("Pictures() returned %d pictures, want 3", len(pics))
	}
	if pics[0] != first || pics[1] != second || pics[2] != third {
		t.Errorf("Pictures() = %v, want [first second third]", pics)
	}

	empty := metadataID3v2{
		header: &id3v2Header{Version: ID3v2_4},
		frames: map[string]interface{}{},
	}
	if got := empty.Pictures(); got != nil {
		t.Errorf("Pictures() = %v, want nil", got)
	}
	if got := empty.Picture(); got != nil {
		t.Errorf("Picture() = %v, want nil", got)
	}
}
