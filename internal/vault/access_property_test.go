package vault

import (
	"math/rand/v2"
	"testing"
	"testing/quick"
)

// Property-based checks of Decide over random mounts, targets and share sets.

var propUsers = []string{"alice", "bob", "carol", "dave"}

type decideCase struct {
	m      Mount
	user   string
	admin  bool
	t      Target
	shares []Share
}

func randID(r *rand.Rand) [16]byte {
	var id [16]byte
	id[0] = byte(r.IntN(6)) // a small space so shares often hit the target
	return id
}

func randUser(r *rand.Rand) string { return propUsers[r.IntN(len(propUsers))] }

func randCase(seed uint64) decideCase {
	r := rand.New(rand.NewPCG(seed, seed^0x9e3779b97f4a7c15))
	c := decideCase{user: randUser(r), admin: r.IntN(4) == 0}
	c.m = Mount{Name: "Media", UserSubpath: r.IntN(3) > 0}
	for i := r.IntN(3); i > 0; i-- {
		c.m.AllowedUsers = append(c.m.AllowedUsers, randUser(r))
	}
	c.t = Target{ItemID: randID(r)}
	if c.m.UserSubpath {
		c.t.OwnerUser = randUser(r)
	}
	for i := r.IntN(3); i > 0; i-- {
		c.t.AncestorIDs = append(c.t.AncestorIDs, randID(r))
	}
	for i := r.IntN(5); i > 0; i-- {
		c.shares = append(c.shares, randShare(r))
	}
	return c
}

func randShare(r *rand.Rand) Share {
	return Share{OwnerUser: randUser(r), RecipientUser: randUser(r), ItemID: randID(r),
		CanWrite: r.IntN(2) == 0, Revoked: r.IntN(4) == 0}
}

func (c decideCase) decide() Rights { return Decide(c.m, c.user, c.admin, c.t, c.shares) }

func checkProperty(t *testing.T, name string, prop func(uint64) bool) {
	t.Helper()
	if err := quick.Check(prop, &quick.Config{MaxCount: 5000}); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
}

// A user outside the allow-list is denied whatever else holds.
func TestDecidePropertyAllowListIsAbsolute(t *testing.T) {
	checkProperty(t, "allow-list", func(seed uint64) bool {
		c := randCase(seed)
		if allowedOnMount(c.m, c.user) {
			return true
		}
		return c.decide() == Deny
	})
}

// Adding a share never lowers anyone's rights.
func TestDecidePropertySharesAreMonotonic(t *testing.T) {
	checkProperty(t, "monotonic", func(seed uint64) bool {
		c := randCase(seed)
		before := c.decide()
		r := rand.New(rand.NewPCG(seed, 7))
		c.shares = append(c.shares, randShare(r))
		return c.decide() >= before
	})
}

// Revoked shares, shares addressed to someone else and, on a per-user mount,
// shares issued by anyone but the subtree owner are inert.
func TestDecidePropertyInertSharesChangeNothing(t *testing.T) {
	checkProperty(t, "inert", func(seed uint64) bool {
		c := randCase(seed)
		var live []Share
		for _, s := range c.shares {
			if s.Revoked || s.RecipientUser != c.user || (c.t.OwnerUser != "" && s.OwnerUser != c.t.OwnerUser) {
				continue
			}
			live = append(live, s)
		}
		return Decide(c.m, c.user, c.admin, c.t, live) == c.decide()
	})
}

// Without shares, a non-admin on a per-user mount reaches only their own subtree.
func TestDecidePropertyNoShareNoForeignAccess(t *testing.T) {
	checkProperty(t, "no share", func(seed uint64) bool {
		c := randCase(seed)
		c.shares = nil
		got := c.decide()
		if c.admin || !c.m.UserSubpath || c.t.OwnerUser == c.user {
			return got == Deny || got == Write
		}
		return got == Deny
	})
}
