package netguard

import (
	"context"
	"errors"
	"net"
	"reflect"
	"testing"
)

func listen(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	return ln.Addr().String()
}

// Every entry on the trusted list is honoured, and only those exact entries.
func TestDialContextTrustsEveryListedAddr(t *testing.T) {
	a, b, other := listen(t), listen(t), listen(t)
	for _, addr := range []string{a, b} {
		conn, err := DialContext(context.Background(), "tcp", addr, a, b)
		if err != nil {
			t.Fatalf("trusted %s should dial: %v", addr, err)
		}
		_ = conn.Close()
	}
	_, err := DialContext(context.Background(), "tcp", other, a, b)
	var blocked *BlockedAddrError
	if !errors.As(err, &blocked) {
		t.Fatalf("untrusted loopback must be refused with *BlockedAddrError, got %v", err)
	}
	if blocked.Addr != other || !blocked.IP.IsLoopback() {
		t.Errorf("BlockedAddrError = %+v, want Addr %s and the loopback IP", blocked, other)
	}
}

func TestDialContextIgnoresEmptyTrustedEntry(t *testing.T) {
	if _, err := DialContext(context.Background(), "tcp", listen(t), ""); err == nil {
		t.Fatal("an empty trusted entry must not trust anything")
	}
}

func TestBlockedAddrErrorMessageNamesIP(t *testing.T) {
	err := &BlockedAddrError{Addr: "10.0.0.1:80", IP: net.ParseIP("10.0.0.1")}
	if got, want := err.Error(), "refusing to fetch from non-public address 10.0.0.1"; got != want {
		t.Errorf("Error() = %q, want %q", got, want)
	}
}

func TestParseTrustedAddrs(t *testing.T) {
	cases := []struct {
		raw            string
		addrs, invalid []string
	}{
		{"", nil, nil},
		{" , ,", nil, nil},
		{"NAS.lan:8080", []string{"nas.lan:8080"}, nil},
		{"10.0.0.5:9117, nas.lan:80", []string{"10.0.0.5:9117", "nas.lan:80"}, nil},
		{"[FD00::1]:443", []string{"[fd00::1]:443"}, nil},
		{"nas.lan", nil, []string{"nas.lan"}},
		{":80", nil, []string{":80"}},
		{"nas.lan:0,nas.lan:65536,nas.lan:http", nil, []string{"nas.lan:0", "nas.lan:65536", "nas.lan:http"}},
		{"ok.lan:1,bad", []string{"ok.lan:1"}, []string{"bad"}},
		{"ok.lan:65535", []string{"ok.lan:65535"}, nil},
	}
	for _, tc := range cases {
		addrs, invalid := ParseTrustedAddrs(tc.raw)
		if !reflect.DeepEqual(addrs, tc.addrs) || !reflect.DeepEqual(invalid, tc.invalid) {
			t.Errorf("ParseTrustedAddrs(%q) = %q, %q; want %q, %q", tc.raw, addrs, invalid, tc.addrs, tc.invalid)
		}
	}
}
