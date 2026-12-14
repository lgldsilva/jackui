package config

import "testing"

func TestMountAudience(t *testing.T) {
	cases := []struct {
		name string
		m    ExternalMount
		user string
		want bool
	}{
		{"legacy open mount, any account", ExternalMount{}, "ana", true},
		{"legacy open mount, anonymous", ExternalMount{}, "", true},
		{"legacy list grants member", ExternalMount{AllowedUsers: []string{"ana"}}, "ana", true},
		{"legacy list refuses other", ExternalMount{AllowedUsers: []string{"ana"}}, "bia", false},
		{"explicit restricted with empty list frees nobody", ExternalMount{Restricted: true}, "ana", false},
		{"explicit restricted with blank names frees nobody", ExternalMount{Restricted: true, AllowedUsers: []string{" ", ""}}, "", false},
		{"explicit restricted grants member", ExternalMount{Restricted: true, AllowedUsers: []string{"ana"}}, "ana", true},
		{"restricted never matches anonymous", ExternalMount{AllowedUsers: []string{""}}, "", false},
	}
	for _, c := range cases {
		if got := c.m.VisibleTo(c.user); got != c.want {
			t.Errorf("%s: VisibleTo(%q)=%v, want %v", c.name, c.user, got, c.want)
		}
	}
	if (ExternalMount{}).IsRestricted() || !(ExternalMount{Restricted: true}).IsRestricted() ||
		!(ExternalMount{AllowedUsers: []string{"x"}}).IsRestricted() {
		t.Fatal("IsRestricted must be true for the explicit flag or a non-empty list")
	}
	if (ExternalMount{Restricted: true, AllowedUsers: []string{" "}}).HasRecipients() {
		t.Fatal("blank names are not recipients")
	}
}
