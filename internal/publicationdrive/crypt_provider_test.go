package publicationdrive

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lgldsilva/jackui/internal/drivecrypt"
	"github.com/lgldsilva/jackui/internal/publicationintent"
	"github.com/lgldsilva/jackui/internal/publicationverify"
)

// memDrive stores uploaded objects by id, remembering the name and folder
// path the provider was asked to use.
type memDrive struct {
	objects map[string][]byte
	names   map[string]string
	partial []byte // what the last upload received before failing
}

func (m *memDrive) Capabilities(context.Context, string) (publicationintent.Capabilities, error) {
	return publicationintent.Capabilities{IdempotentCreateByKey: true, ExactVersionRead: true}, nil
}

func (m *memDrive) LookupByIdempotencyKey(context.Context, string, string, string) (publicationintent.RemoteObject, bool, error) {
	return publicationintent.RemoteObject{}, false, nil
}

func (m *memDrive) Upload(ctx context.Context, account, _, key string, size int64, body io.Reader) (publicationintent.RemoteObject, error) {
	b, err := io.ReadAll(io.LimitReader(body, size))
	m.partial = b
	if err != nil {
		return publicationintent.RemoteObject{}, err
	}
	if int64(len(b)) != size {
		return publicationintent.RemoteObject{}, errors.New("short body")
	}
	id := "id-" + key
	m.objects[id] = b
	m.names[id] = path.Join(publicationintent.RemoteDirFrom(ctx), publicationintent.DisplayNameFrom(ctx))
	return publicationintent.RemoteObject{AccountID: account, ObjectID: id, Version: "v1"}, nil
}

func (m *memDrive) Lookup(_ context.Context, account, id string) (publicationverify.Metadata, error) {
	return publicationverify.Metadata{AccountID: account, ObjectID: id, Version: "v1", Size: int64(len(m.objects[id]))}, nil
}

func (m *memDrive) OpenVersion(_ context.Context, _, id, _ string) (io.ReadCloser, error) {
	return io.NopCloser(bytes.NewReader(m.objects[id])), nil
}

func newCryptFixture(t *testing.T, password string) (*CryptProvider, *memDrive) {
	t.Helper()
	drive := &memDrive{objects: map[string][]byte{}, names: map[string]string{}}
	cp := &CryptProvider{UploadProvider: drive, Encrypted: func(_ context.Context, _, dest string) (bool, error) {
		return dest == "secret", nil
	}}
	if password != "" {
		c, err := drivecrypt.New(password, "salt")
		if err != nil {
			t.Fatal(err)
		}
		cp.Cipher = c
	}
	return cp, drive
}

func upload(t *testing.T, cp *CryptProvider, dest, dir, name string, plain []byte) (publicationintent.RemoteObject, error) {
	t.Helper()
	ctx := publicationintent.WithRemoteDir(publicationintent.WithDisplayName(context.Background(), name), dir)
	return cp.Upload(ctx, "acct", dest, "swarm/"+name, int64(len(plain)), bytes.NewReader(plain))
}

func verify(t *testing.T, cp *CryptProvider, remote publicationintent.RemoteObject, plain []byte) error {
	t.Helper()
	sum := sha256.Sum256(plain)
	_, err := publicationverify.Verify(context.Background(), cp, publicationverify.Expectation{
		AccountID: "acct", ObjectID: remote.ObjectID, Version: "v1", Size: int64(len(plain)), SHA256: hex.EncodeToString(sum[:])})
	return err
}

func TestCryptProviderEncryptsAndVerifiesPlaintext(t *testing.T) {
	cp, drive := newCryptFixture(t, "pw")
	plain := make([]byte, 200_000)
	_, _ = rand.Read(plain)
	remote, err := upload(t, cp, "secret", "Show/S01", "ep 01.mkv", plain)
	if err != nil {
		t.Fatal(err)
	}
	stored := drive.objects[remote.ObjectID]
	if !bytes.HasPrefix(stored, []byte(cryptMagic)) || int64(len(stored)) != drivecrypt.EncryptedSize(int64(len(plain))) {
		t.Fatalf("stored object is not an rclone crypt file of the right size (%d bytes)", len(stored))
	}
	if want := cp.Cipher.EncryptPath("Show/S01/ep 01.mkv"); drive.names[remote.ObjectID] != want {
		t.Fatalf("stored under %q, want encrypted %q", drive.names[remote.ObjectID], want)
	}
	if strings.Contains(drive.names[remote.ObjectID], "Show") || bytes.Contains(stored, plain[:64]) {
		t.Fatal("plaintext leaked into the stored name or bytes")
	}
	if err := verify(t, cp, remote, plain); err != nil {
		t.Fatalf("readback of the plaintext must verify: %v", err)
	}
	if err := verify(t, cp, remote, append([]byte{plain[0] ^ 1}, plain[1:]...)); err == nil {
		t.Fatal("a different plaintext must not verify")
	}
}

func TestCryptProviderPlainDestinationUntouched(t *testing.T) {
	cp, drive := newCryptFixture(t, "pw")
	plain := []byte("hello, plain Drive")
	remote, err := upload(t, cp, "open", "Pack", "a.txt", plain)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(drive.objects[remote.ObjectID], plain) || drive.names[remote.ObjectID] != "Pack/a.txt" {
		t.Fatalf("plain destination changed: %q at %q", drive.objects[remote.ObjectID], drive.names[remote.ObjectID])
	}
	if err := verify(t, cp, remote, plain); err != nil {
		t.Fatalf("plain object must verify on a node with a password: %v", err)
	}
	noKey, _ := newCryptFixture(t, "")
	noKey.UploadProvider = drive
	if err := verify(t, noKey, remote, plain); err != nil {
		t.Fatalf("plain object must verify on a node without a password: %v", err)
	}
}

func TestCryptProviderRefusesWithoutPassword(t *testing.T) {
	cp, drive := newCryptFixture(t, "")
	if _, err := upload(t, cp, "secret", "", "x.mkv", []byte("data")); !errors.Is(err, ErrCryptKeyMissing) {
		t.Fatalf("err = %v, want ErrCryptKeyMissing", err)
	}
	if len(drive.objects) != 0 {
		t.Fatal("nothing may be uploaded in the clear to an encrypted destination")
	}
	cp.Encrypted = func(context.Context, string, string) (bool, error) { return false, ErrDestinationUnknown }
	if _, err := upload(t, cp, "secret", "", "x.mkv", []byte("data")); !errors.Is(err, ErrDestinationUnknown) {
		t.Fatalf("an unknown destination must fail, got %v", err)
	}
}

// What the provider stores must play back through a real rclone crypt remote
// with the same password and salt (the user's mount).
func TestCryptProviderObjectReadableByRclone(t *testing.T) {
	bin, err := exec.LookPath("rclone")
	if err != nil {
		t.Skip("rclone not installed")
	}
	cp, drive := newCryptFixture(t, "pw")
	plain := make([]byte, 70_000)
	_, _ = rand.Read(plain)
	remote, err := upload(t, cp, "secret", "Filme (2020)", "filme.mkv", plain)
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	dst := filepath.Join(root, filepath.FromSlash(drive.names[remote.ObjectID]))
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dst, drive.objects[remote.ObjectID], 0o600); err != nil {
		t.Fatal(err)
	}
	obscure := func(s string) string {
		out, err := exec.Command(bin, "obscure", s).Output()
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(string(out))
	}
	cmd := exec.Command(bin, "cat", "secret:Filme (2020)/filme.mkv")
	cmd.Env = append(os.Environ(), "RCLONE_CONFIG="+filepath.Join(t.TempDir(), "none.conf"),
		"RCLONE_CONFIG_SECRET_TYPE=crypt", "RCLONE_CONFIG_SECRET_REMOTE="+root,
		"RCLONE_CONFIG_SECRET_PASSWORD="+obscure("pw"), "RCLONE_CONFIG_SECRET_PASSWORD2="+obscure("salt"))
	got, err := cmd.Output()
	if err != nil || !bytes.Equal(got, plain) {
		t.Fatalf("rclone read %d bytes (err %v), want the %d-byte plaintext", len(got), err, len(plain))
	}
}

// A block that fails authentication is a terminal digest mismatch, not a
// read error the executor would retry forever.
func TestCryptProviderTamperedObjectIsDigestMismatch(t *testing.T) {
	cp, drive := newCryptFixture(t, "pw")
	plain := make([]byte, 100_000)
	remote, err := upload(t, cp, "secret", "", "a.bin", plain)
	if err != nil {
		t.Fatal(err)
	}
	drive.objects[remote.ObjectID][len(cryptMagic)+30] ^= 1 // inside the first block
	if err := verify(t, cp, remote, plain); !errors.Is(err, publicationverify.ErrDigestMismatch) {
		t.Fatalf("err=%v, want ErrDigestMismatch", err)
	}
}

// A body that fails mid-upload sends no short sealed block.
func TestCryptProviderFailingBodySendsWholeBlocksOnly(t *testing.T) {
	cp, drive := newCryptFixture(t, "pw")
	boom := errors.New("swarm read failed")
	body := io.MultiReader(bytes.NewReader(make([]byte, 70_000)), iotestErr{boom})
	ctx := publicationintent.WithDisplayName(context.Background(), "b.bin")
	if _, err := cp.Upload(ctx, "acct", "secret", "swarm/b", 200_000, body); !errors.Is(err, boom) {
		t.Fatalf("err=%v, want the body's failure", err)
	}
	if got, want := len(drive.partial), 32+64*1024+16; got != want {
		t.Fatalf("sent %d bytes, want header + one whole block = %d", got, want)
	}
}

type iotestErr struct{ err error }

func (e iotestErr) Read([]byte) (int, error) { return 0, e.err }
