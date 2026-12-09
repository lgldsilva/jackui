package vault

import (
	"fmt"
	"testing"
)

func id(n byte) [16]byte {
	var out [16]byte
	out[0] = n
	return out
}

func TestDecideRules(t *testing.T) {
	parent, child, sibling := id(1), id(2), id(3)
	open := Mount{Name: "Media"}
	restricted := Mount{Name: "Media", AllowedUsers: []string{"alice", "bob"}}
	subpath := Mount{Name: "Media", AllowedUsers: []string{"alice", "bob"}, UserSubpath: true}
	target := Target{OwnerUser: "alice", ItemID: child, AncestorIDs: [][16]byte{parent}}

	cases := []struct {
		name   string
		mount  Mount
		user   string
		admin  bool
		target Target
		shares []Share
		want   Rights
	}{
		{"no user", open, "", false, target, nil, Deny},
		{"admin still needs the allow-list", restricted, "root", true, target, nil, Deny},
		{"admin allowed", restricted, "alice", true, target, nil, Write},
		{"open mount", open, "carol", false, target, nil, Write},
		{"not allowed", restricted, "carol", false, target, nil, Deny},
		{"different case is a different account", restricted, "ALICE", false, target, nil, Deny},
		{"subpath owner", subpath, "alice", false, target, nil, Write},
		{"subpath stranger", subpath, "bob", false, target, nil, Deny},
		{"owner empty user", subpath, "", false, target, nil, Deny},
		{"read share on item", subpath, "bob", false, target,
			[]Share{{OwnerUser: "alice", RecipientUser: "bob", ItemID: child}}, Read},
		{"write share on item", subpath, "bob", false, target,
			[]Share{{OwnerUser: "alice", RecipientUser: "bob", ItemID: child, CanWrite: true}}, Write},
		{"share on ancestor", subpath, "bob", false, target,
			[]Share{{OwnerUser: "alice", RecipientUser: "bob", ItemID: parent}}, Read},
		{"share on sibling", subpath, "bob", false, target,
			[]Share{{OwnerUser: "alice", RecipientUser: "bob", ItemID: sibling}}, Deny},
		{"revoked share", subpath, "bob", false, target,
			[]Share{{OwnerUser: "alice", RecipientUser: "bob", ItemID: child, Revoked: true}}, Deny},
		{"share to someone else", subpath, "bob", false, target,
			[]Share{{OwnerUser: "alice", RecipientUser: "carol", ItemID: child}}, Deny},
		{"read then write", subpath, "bob", false, target,
			[]Share{{OwnerUser: "alice", RecipientUser: "bob", ItemID: child}, {OwnerUser: "alice", RecipientUser: "bob", ItemID: child, CanWrite: true}}, Write},
		{"removed from mount with share", Mount{Name: "Media", AllowedUsers: []string{"alice"}, UserSubpath: true}, "bob", false, target,
			[]Share{{OwnerUser: "alice", RecipientUser: "bob", ItemID: child}}, Deny},
		{"grant not issued by the subtree owner", subpath, "bob", false, target,
			[]Share{{OwnerUser: "mallory", RecipientUser: "bob", ItemID: child}}, Deny},
		{"substring username is not a match", restricted, "ali", false, target, nil, Deny},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := Decide(tc.mount, tc.user, tc.admin, tc.target, tc.shares); got != tc.want {
				t.Fatalf("Decide = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestRights(t *testing.T) {
	for _, tc := range []struct {
		r     Rights
		read  bool
		write bool
		label string
	}{
		{Deny, false, false, "deny"},
		{Read, true, false, "read"},
		{Write, true, true, "write"},
	} {
		if tc.r.AllowsRead() != tc.read || tc.r.AllowsWrite() != tc.write || tc.r.String() != tc.label {
			t.Fatalf("rights %d: read=%v write=%v label=%q", tc.r, tc.r.AllowsRead(), tc.r.AllowsWrite(), tc.r.String())
		}
	}
	if got := Rights(200).String(); got != "deny" {
		t.Fatalf("unknown rights label = %q", got)
	}
}

func ExampleDecide() {
	fmt.Println(Decide(Mount{Name: "Media"}, "alice", false, Target{}, nil))
	// Output: write
}
