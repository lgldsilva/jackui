package downloads

import (
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestSanitizeFolderName(t *testing.T) {
	cases := map[string]string{
		"Breaking Bad S01 1080p": "Breaking Bad S01 1080p",
		"":                       "download",
		"   ":                    "download",
		".":                      "download",
		"..":                     "download",
		"a/b/c":                  "a_b_c",    // path separators neutralized
		"foo\\bar":               "foo_bar",  // backslash too
		"trailing...":            "trailing", // trailing dots stripped
		"name.with.dots.mkv":     "name.with.dots.mkv",
	}
	for in, want := range cases {
		if got := sanitizeFolderName(in); got != want {
			t.Errorf("sanitizeFolderName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSanitizeFolderName_NeverEscapes(t *testing.T) {
	// Whatever the input, the result must be a single, safe path segment: no
	// separators, not "." or "..", and joining it must stay under the base dir.
	base := "/data/downloads/user"
	for _, in := range []string{"../../etc/passwd", "..", ".", "/abs/path", "a/../../b", "", "\x00\x01weird"} {
		seg := sanitizeFolderName(in)
		if strings.ContainsAny(seg, `/\`) {
			t.Errorf("sanitizeFolderName(%q)=%q contains a path separator", in, seg)
		}
		if seg == "." || seg == ".." || seg == "" {
			t.Errorf("sanitizeFolderName(%q)=%q is an unsafe segment", in, seg)
		}
		joined := filepath.Join(base, seg)
		if !strings.HasPrefix(joined, base+"/") {
			t.Errorf("sanitizeFolderName(%q)=%q escapes base: %q", in, seg, joined)
		}
	}
}

func TestSanitizeFolderName_CapsLength(t *testing.T) {
	long := strings.Repeat("x", 500)
	if got := sanitizeFolderName(long); len(got) > 200 {
		t.Errorf("expected length capped at 200, got %d", len(got))
	}
}

// A name cut in the middle of a character cannot be stored (the database
// refuses the path) nor judged by the access policy, so the cap never splits one.
func TestSanitizeFolderName_CapKeepsWholeCharacters(t *testing.T) {
	for _, in := range []string{
		strings.Repeat("日", 67),            // 201 bytes: the cap falls inside a character
		"Show " + strings.Repeat("ã", 100), // same, two-byte characters
		strings.Repeat("x", 199) + "😀",     // four bytes straddling the cap
		strings.Repeat("x", 200) + "日",
	} {
		got := sanitizeFolderName(in)
		if !utf8.ValidString(got) || len(got) > 200 || len(got) < 197 {
			t.Errorf("sanitizeFolderName(%q) = %q (%d bytes)", in, got, len(got))
		}
	}
}

// Downloads in flight keep their folder across an upgrade: every name the old
// rule turned into a storable folder still maps to that exact folder.
func TestSanitizeFolderName_KeepsExistingFolders(t *testing.T) {
	for in, want := range map[string]string{
		"latin1-\xe9\xff-name":         "latin1-\uFFFD\uFFFD-name", // bad bytes were already replaced one by one
		"next\u0085line":               "next\u0085line",           // C1 controls were kept
		strings.Repeat("日", 66) + "ab": strings.Repeat("日", 66) + "ab",
		"tab\there\x7f":                "tabhere",
	} {
		if got := sanitizeFolderName(in); got != want {
			t.Errorf("sanitizeFolderName(%q) = %q, want %q", in, got, want)
		}
	}
}
