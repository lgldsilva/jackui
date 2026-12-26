package parser

import (
	"slices"
	"testing"
)

func TestParseReleaseSourceAndCodecAliases(t *testing.T) {
	for _, tc := range []struct{ title, source, codec string }{
		{"Film.HDTV.XviD", "HDTV", "XVID"},
		{"Film.HDRip.AV1", "HDRip", "AV1"},
		{"Film.DVD.DivX", "DVDRip", "DIVX"},
		{"Film.DVDScr.AVC", "DVDScr", "x264"},
		{"Film.HD-CAM.h.264", "CAM", "x264"},
		{"Film.HD-TS.x.265", "TS", "x265"},
		{"Film.WP.HEVC", "Workprint", "x265"},
	} {
		q := Parse(tc.title)
		if q.Source != tc.source || q.Codec != tc.codec {
			t.Errorf("%q: source/codec = %q/%q, want %q/%q", tc.title, q.Source, q.Codec, tc.source, tc.codec)
		}
	}
}

func TestParseAudioTracksNormalizesBeforeDeduplication(t *testing.T) {
	title := "Film.DTS-HD.DTSHD.DTS.TrueHD.AC3.DD5.1.AAC.OPUS.Mp3.FLAC.DDP5.1.EAC3"
	want := []string{"DTS-HD", "DTS", "TrueHD", "AC3", "AAC", "Opus", "MP3", "FLAC", "EAC3"}
	if got := Parse(title).Audio; !slices.Equal(got, want) {
		t.Errorf("tracks = %v, want %v", got, want)
	}
}

func TestParseGroupRejectsMediaTagsAndYears(t *testing.T) {
	for _, tc := range []struct{ suffix, group string }{
		{"x264", ""}, {"DTS", ""}, {"mkv", ""}, {"2025", ""}, {"DDG", "DDG"},
	} {
		if got := Parse("Film.1080p-" + tc.suffix).Group; got != tc.group {
			t.Errorf("group for %q = %q, want %q", tc.suffix, got, tc.group)
		}
	}
}
