package streamer

import (
	"bytes"
	"errors"
	"math"
	"os"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"
)

const keyedComment = "Get it at https://t.org/download/1?passkey=SECRET"

// factsWith returns the facts of a small torrent with that comment.
func factsWith(t testing.TB, comment string, trackers ...string) MetainfoFacts {
	t.Helper()
	raw, err := bencode.Marshal(metainfo.Info{Name: "a.bin", Length: 3, PieceLength: 16384, Pieces: make([]byte, 20)})
	if err != nil {
		t.Fatal(err)
	}
	mi := &metainfo.MetaInfo{InfoBytes: raw, Comment: comment, CreatedBy: comment}
	for _, tr := range trackers {
		mi.AnnounceList = append(mi.AnnounceList, []string{tr})
	}
	f, ok := factsOf(mi.HashInfoBytes(), mi)
	if !ok {
		t.Fatal("no facts")
	}
	if f.Comment != f.CreatedBy {
		t.Errorf("comment %q and author %q must be treated alike", f.Comment, f.CreatedBy)
	}
	return f
}

// The size and cost of the text have a bound whatever the .torrent holds. The
// trackers are few and only next to a short text on purpose: replacing them in
// the text used to multiply it once per tracker.
func TestMetainfoTextStaysSmall(t *testing.T) {
	trackers := []string{"r", "r", "r", "r", "r", "r", "r", "r"}
	for name, comment := range map[string]string{
		"trackers":    strings.Repeat("r", 1000),
		"huge":        strings.Repeat("x", 1<<20),
		"schemes":     strings.Repeat("a://", 1<<18),
		"keys":        strings.Repeat("passkey=", 1<<17),
		"key names":   strings.Repeat("passkey ", 1<<17),
		"key paths":   strings.Repeat("token/%2f", 1<<17),
		"percents":    strings.Repeat("%25", 1<<18),
		"numbers":     strings.Repeat("1.1.1/", 1<<18),
		"slashes":     strings.Repeat("/", 1<<20),
		"no space":    strings.Repeat("https://t.org/x@", 1<<16),
		"escaped":     strings.Repeat("%3a%2f%2f", 1<<17),
		"wrong utf-8": strings.Repeat("\xff", 1<<20),
	} {
		tiers := trackers
		if len(comment) > 1000 {
			tiers = nil
		}
		// The counter is the whole process's, where earlier tests may still have
		// work under way: the least of a few readings is ours.
		var f MetainfoFacts
		spent, took := uint64(math.MaxUint64), time.Hour
		for range 5 {
			var before, after runtime.MemStats
			runtime.ReadMemStats(&before)
			start := time.Now()
			f = factsWith(t, comment, tiers...)
			took = min(took, time.Since(start))
			runtime.ReadMemStats(&after)
			spent = min(spent, after.TotalAlloc-before.TotalAlloc)
		}
		if len(f.Comment) > 4096 {
			t.Errorf("%s: %d bytes shown", name, len(f.Comment))
		}
		if spent > 256<<10 {
			t.Errorf("%s: %d bytes allocated", name, spent)
		}
		if took > time.Second {
			t.Errorf("%s: took %v", name, took)
		}
	}
}

func TestMetainfoTextKeepsOnlyOrigins(t *testing.T) {
	for text, want := range map[string]string{
		"plain text, 50/50 and v1.0/beta":              "plain text, 50/50 and v1.0/beta",
		"mktorrent/1.1":                                "mktorrent/1.1",
		"uTorrent/3.5.5":                               "uTorrent/3.5.5",
		"":                                             "",
		keyedComment:                                   "Get it at https://t.org",
		"https://t.org/SECRET/announce":                "https://t.org",
		"https://t.org/a/SECRET":                       "https://t.org",
		"HTTPS://T.org:8443/SECRET":                    "https://T.org:8443",
		"https://me:SECRET@t.org/x":                    "https://t.org",
		"https://SECRET@t.org":                         "https://t.org",
		"https://t.org?k=SECRET":                       "https://t.org",
		"https://t.org#SECRET":                         "https://t.org",
		`https://t.org\SECRET`:                         "https://t.org",
		"https://t.org,SECRET":                         "https://t.org",
		"https://t.org:SECRET/x":                       "https://t.org",
		"udp://t.org:80/SECRET":                        "udp://t.org:80",
		"x+y-z.1://t.org/SECRET":                       "x+y-z.1://t.org",
		"(https://t.org/SECRET), then":                 "(https://t.org), then",
		`<a href="https://t.org/SECRET">it</a>`:        `<a href="https://t.org">it</a>`,
		"at:https://t.org/SECRET.":                     "at:https://t.org.",
		"see,https://t.org/SECRET":                     "see,https://t.org",
		"1https://t.org/SECRET":                        "1https://t.org",
		"https://a.org/?u=https://b.org/SECRET":        "https://a.org",
		"https://a.org/SECRET|https://b.org/SECRET":    "https://a.org",
		"a.org/SECRET|https://b.org/SECRET":            "a.org",
		"https://a.org/SECRET\nudp://b.org/SECRET":     "https://a.org\nudp://b.org",
		"https://[2001:db8::1]:80/SECRET":              "https://[2001:db8::1]:80",
		"https://é.org/SECRET":                         "https://é.org",
		"://t.org/SECRET":                              "://t.org",
		"//t.org/SECRET":                               "//t.org",
		"www.t.org/SECRET":                             "www.t.org",
		"t.org?passkey=SECRET":                         "t.org",
		"t.org:80/SECRET":                              "t.org:80",
		"magnet:?xt=urn:btih:x&tr=http%3A%2F%2FSECRET": "magnet:",
		"MAGNET:?dn=SECRET":                            "MAGNET:",
		"go https%3A%2F%2Ft.org%2FSECRET now":          "go https now",
		"at:t.org/SECRET":                              "at:t.org",
		"x=SECRET@t.org/x":                             "t.org",
		`https:\/\/t.org\/SECRET`:                      `https:\/\/t.org`,
		"10.0.0.1/SECRET":                              "10.0.0.1",
		"and/or,t.org/SECRET":                          "and/or,t.org",
		"12:30/13:30":                                  "12:30/13:30",
		"https://t.org:80SECRET/x":                     "https://t.org",
		"https://t.org:12345678/x":                     "https://t.org",
		"https://[SECRET]/x":                           "https://",
		"https://[fe80::1%SECRET]/x":                   "https://",
		"https://[SECRET":                              "https://",
		"https://t.org.":                               "https://t.org.",
		"a.org/SECRET,":                                "a.org,",
		"t.org/x,magnet:?tr=SECRET":                    "t.org",
		"t.org%2FSECRET":                               "t.org",
		"t.org:80%2FSECRET":                            "t.org:80",
		"t.org%252FSECRET":                             "t.org",
		"t.org%3Fk%3DSECRET":                           "t.org",
		"t.org./SECRET":                                "t.org.",
		"t.i2p/SECRET":                                 "t.i2p",
		"t.xn--p1ai/SECRET":                            "t.xn--p1ai",
		"localhost:80/SECRET":                          "localhost:80",
		"localhost/SECRET":                             "localhost",
		"SECRET%40t.org/x":                             "t.org",
		"go https%253A%252F%252Ft.org%252FSECRET now":  "go https now",
		"https:%252F%252Ft.org%252FSECRET":             "https:",
		"magnet%3A%3Fdn%3DSECRET":                      "magnet",
		"magnet:%3Fdn%3DSECRET":                        "magnet:",
		"100%25 and 50%/50%":                           "100%25 and 50%/50%",
		"https://t.org:80./SECRET":                     "https://t.org:80",
		"t.org.?":                                      "t.org.?",
		"a%2F%2FSECRET":                                "a",
		"mailto:me@t.org":                              "mailto:me@t.org",
	} {
		if got := factsWith(t, text).Comment; got != want {
			t.Errorf("%q → %q, want %q", text, got, want)
		}
		if again := cleanText(want); again != want {
			t.Errorf("%q → %q when cleaned again", want, again)
		}
	}
	// A tracker contained in another one used to be cut out first.
	got := factsWith(t, "https://t.org/SECRET", "https://t.org", "https://t.org/SECRET").Comment
	if strings.Contains(got, "SECRET") {
		t.Errorf("with trackers: %q", got)
	}
}

func TestMetainfoTextBlanksKeys(t *testing.T) {
	for text, want := range map[string]string{
		"passkey=SECRET":                   "passkey=*",
		"passkey=SECRET next":              "passkey=* next",
		"my passkey: SECRET12, ok":         "my passkey: *, ok",
		"passkey SECRET12":                 "passkey *",
		"PassKey = SECRET":                 "PassKey = *",
		"passkey\n=\nSECRET":               "passkey\n=\n*",
		"passkey-SECRET12":                 "passkey-*",
		"passkey|SECRET12":                 "passkey|*",
		"passkey->SECRET12":                "passkey->*",
		`passkey="SECRET"`:                 `passkey="*"`,
		"passkey%3DSECRET":                 "passkey%3D*",
		"a%26auth%3dSECRET":                "a%26auth%3d*",
		"passkey%253DSECRET":               "passkey%253D*",
		"x&torrent_pass=SECRET&y=SECRET":   "x&torrent_pass=*",
		"torrent-pass:SECRET12":            "torrent-pass:*",
		"authkey=SECRET":                   "authkey=*",
		"auth=SECRET":                      "auth=*",
		"auth : SECRET12":                  "auth : *",
		"X-Auth: SECRET12":                 "X-Auth: *",
		"token=SECRET":                     "token=*",
		"access_token:SECRET12":            "access_token:*",
		"accessToken: SECRET12":            "accessToken: *",
		"api_key=SECRET":                   "api_key=*",
		"rsskey=SECRET":                    "rsskey=*",
		"key=SECRET":                       "key=*",
		"auth=SECRET,https://t.org/SECRET": "auth=*",
		"(passkey=SECRET)":                 "(passkey=*)",
		"https://t.org/x?passkey= SECRET":  "https://t.org *",
		"Author: Bob":                      "Author: Bob",
		"token ring, key of C, auth by me, pass-through": "token ring, key of C, auth by me, pass-through",
		"torrent_pass SECRET12":                          "torrent_pass *",
		"passkey2=SECRET":                                "passkey2=*",
		"passkeys":                                       "passkeys",
		"AUTH: SECRET12":                                 "AUTH: *",
		"PASSWORD=SECRET":                                "PASSWORD=*",
		"torrentPass=SECRET":                             "torrentPass=*",
		"token: %53ECRET12":                              "token: *",
		"passkey: abcdefabcdefabcd":                      "passkey: *",
		"passkey: MFRGGZDFMZTWQYLT":                      "passkey: *",
		"password: www.site.com":                         "password: www.site.com",
		"Archive pass: 1234":                             "Archive pass: 1234",
		"password: SECRET12":                             "password: SECRET12",
		"pwd|SECRET12":                                   "pwd|SECRET12",
		"passwd/SECRET12":                                "passwd/SECRET12",
		"The secret: a love story":                       "The secret: a love story",
		"API key support added":                          "API key support added",
		"My Passkey guide":                               "My Passkey guide",
		"Token/coin":                                     "Token/coin",
		"monkey=banana":                                  "monkey=banana",
		"passkey: 1234567":                               "passkey: 1234567",
		"token: something":                               "token: something",
	} {
		if got := factsWith(t, text).Comment; got != want {
			t.Errorf("%q → %q, want %q", text, got, want)
		}
		if again := cleanText(want); again != want {
			t.Errorf("%q → %q when cleaned again", want, again)
		}
	}
}

// Whatever surrounds a link, its key goes and nothing grows.
func FuzzCleanText(f *testing.F) {
	for _, s := range []string{"", "(", "x,", "https://", "a.org/", "magnet:?", "%3A%2f", "\xff", "@", ":80", "[", "é.", "\\/"} {
		f.Add(s, ")")
		f.Add(s, " passkey: K, auth%3dK")
	}
	f.Add("a.b\xff\xffhttps://é:8080:.éa.b.", "")
	f.Fuzz(func(t *testing.T, before, after string) {
		text := before + "https://me:SECRET@t.org/SECRET?k=SECRET" + after
		if strings.Contains(before+after, "SECRET") || len(text) > maxMetainfoText {
			t.Skip()
		}
		got := cleanText(text)
		if strings.Contains(got, "SECRET") || len(got) > len(text) {
			t.Errorf("%q → %q", text, got)
		}
		alone := cleanText(before)
		if again := cleanText(alone); len(again) > len(alone) || len(alone) > len(before) {
			t.Errorf("%q → %q → %q", before, alone, again)
		}
	})
}

// Whatever separates a key from its name, it goes.
func FuzzBlankKeys(f *testing.F) {
	for _, sep := range []string{" ", "=", "%3D", "%253a", "_", " -> ", "\n", "://", "%C3%97", "\xa0", "?x@", "%", "'"} {
		f.Add("a ", sep)
	}
	f.Fuzz(func(t *testing.T, before, sep string) {
		text := before + " passkey" + sep + "SECRET12"
		plain := unescape(strings.ToValidUTF8(sep, "")).s
		if plain == "" || strings.Contains(plain, "*") || strings.ContainsFunc(plain, isAlnum) || strings.Contains(before, "=") || len(text) > maxMetainfoText {
			t.Skip()
		}
		if got := cleanText(text); strings.Contains(got, "SECRET") && !strings.Contains(before, "SECRET") {
			t.Errorf("%q → %q", text, got)
		}
	})
}

// Whatever writes the cached .torrent, it holds no more than what is shown:
// other users can download it.
func TestCachedTorrentHasOnlyCleanText(t *testing.T) {
	long := keyedComment + strings.Repeat("x", 9000)
	for name, write := range map[string]func(*Streamer, *metainfo.MetaInfo) error{
		"import": func(s *Streamer, mi *metainfo.MetaInfo) error {
			var doc bytes.Buffer
			if err := mi.Write(&doc); err != nil {
				return err
			}
			_, _, err := s.ImportTorrentBytes(doc.Bytes())
			return err
		},
		"save": func(s *Streamer, mi *metainfo.MetaInfo) error { return s.SaveMetainfo(mi) },
		"add": func(s *Streamer, mi *metainfo.MetaInfo) error {
			_, err := s.AddMetainfo(t.Context(), mi)
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			s, err := NewOfflineForTesting(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer s.client.Close()
			mi := authoredTorrent(t)
			mi.Comment, mi.CreatedBy = long, long
			if err := write(s, mi); err != nil {
				t.Fatal(err)
			}
			doc, err := os.ReadFile(s.metainfoPath(mi.HashInfoBytes()))
			if err != nil {
				t.Fatal(err)
			}
			if bytes.Contains(doc, []byte("download/1")) || len(doc) > 1024 {
				t.Errorf("cached %d bytes: %.300q", len(doc), doc)
			}
			if got := s.loadCachedMetainfo(mi.HashInfoBytes()); got == nil || got.CreationDate != mi.CreationDate || !slices.Contains(trackersFromMetainfo(got), mi.Announce) {
				t.Errorf("the rest must be kept, got %+v", got)
			}
			if mi.Comment != long {
				t.Error("the caller's metainfo must not change")
			}
		})
	}
}

func authorsKept(s *Streamer) (n int) {
	s.authors.Range(func(_, _ any) bool { n++; return true })
	return n
}

// What is remembered of an author ends with the add, whatever became of it.
func TestAuthorsAreForgotten(t *testing.T) {
	open := func(t *testing.T) (*Streamer, *metainfo.MetaInfo) {
		s, err := NewOfflineForTesting(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { s.client.Close() })
		return s, authoredTorrent(t)
	}
	t.Run("relocated and cached", func(t *testing.T) {
		s, mi := open(t)
		h := mi.HashInfoBytes()
		if _, err := s.AddMetainfo(t.Context(), mi); err != nil {
			t.Fatal(err)
		}
		s.markRelocated(h, s.active[h].t, map[int]string{0: "/bulk/a"})
		if _, err := s.AddMetainfo(t.Context(), mi); err != nil {
			t.Fatal(err)
		}
		if n := authorsKept(s); n != 0 {
			t.Errorf("%d authors kept", n)
		}
	})
	t.Run("failed", func(t *testing.T) {
		s, mi := open(t)
		s.cfg.MetadataWait = time.Millisecond
		tor, _ := s.client.AddTorrentInfoHash(mi.HashInfoBytes())
		s.beginAddWait(tor.InfoHash()) // direct client open bypasses addSpec
		if _, err := s.finishAdd(t.Context(), tor, mi); !errors.Is(err, ErrMetadataTimeout) {
			t.Fatalf("err = %v", err)
		}
		if n := authorsKept(s); n != 0 {
			t.Errorf("%d authors kept", n)
		}
	})
	t.Run("small", func(t *testing.T) {
		s, mi := open(t)
		mi.Comment = strings.Repeat("x", 1<<20)
		s.rememberAuthorship(mi.HashInfoBytes(), mi)
		s.authors.Range(func(k, _ any) bool {
			if a, ok := k.(*addingAuthor); !ok || len(a.comment) > 4096 {
				t.Errorf("%d bytes of comment kept", len(a.comment))
			}
			return true
		})
	})
	// A magnet's add, or a second upload, ends while the first is under way.
	t.Run("by their own add only", func(t *testing.T) {
		s, mi := open(t)
		h := mi.HashInfoBytes()
		first := s.rememberAuthorship(h, mi)
		s.cfg.MetadataWait = time.Millisecond
		tor, _ := s.client.AddTorrentInfoHash(h)
		for _, theirs := range []*metainfo.MetaInfo{nil, mi} {
			s.beginAddWait(tor.InfoHash()) // direct client open bypasses addSpec
			if _, err := s.finishAdd(t.Context(), tor, theirs); !errors.Is(err, ErrMetadataTimeout) {
				t.Fatalf("err = %v", err)
			}
		}
		var got metainfo.MetaInfo
		s.restoreAuthorship(metainfo.Hash{1}, &got)
		if got.Comment != "" {
			t.Errorf("another torrent got the author: %q", got.Comment)
		}
		s.restoreAuthorship(h, &got)
		if want := cleanText(mi.Comment); want == "" || got.Comment != want {
			t.Errorf("comment = %q, want %q", got.Comment, want)
		}
		first()
		if n := authorsKept(s); n != 0 {
			t.Errorf("%d authors kept", n)
		}
	})
}

// Serving a .torrent from before texts were cleaned never writes to the cache:
// an add may have put a newer one there meanwhile.
func TestOpenCleanMetainfoLeavesTheCacheAlone(t *testing.T) {
	s := NewForTesting()
	s.metainfoDir = t.TempDir()
	mi := authoredTorrent(t)
	h := mi.HashInfoBytes()
	for _, comment := range []string{keyedComment, "clean"} {
		mi.Comment = comment
		var doc bytes.Buffer
		if err := mi.Write(&doc); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(s.metainfoPath(h), doc.Bytes(), 0o600); err != nil {
			t.Fatal(err)
		}
		f, err := s.OpenCleanMetainfo(t.Context(), h)
		if err != nil {
			t.Fatal(err)
		}
		got, err := metainfo.Load(f)
		_ = f.Close()
		if err != nil || got.Comment != cleanText(comment) || got.HashInfoBytes() != h {
			t.Errorf("served %+v, %v", got, err)
		}
		if left, err := os.ReadFile(s.metainfoPath(h)); err != nil || !bytes.Equal(left, doc.Bytes()) {
			t.Errorf("the cached file changed: %v", err)
		}
		if files, _ := os.ReadDir(s.metainfoDir); len(files) != 1 {
			t.Errorf("%d files left, want the cached one", len(files))
		}
	}
}
