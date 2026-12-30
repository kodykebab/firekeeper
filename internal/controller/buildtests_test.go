package controller

import "testing"

func TestTestAddress(t *testing.T) {
	databases := map[string][]newPassword{"postgres": {{old: nil, new: []byte("NEW0")}, {old: []byte("p@ss/1"), new: []byte("NEW1")}}, "redis": {{old: []byte("other"), new: []byte("NEW2")}}}
	for name, test := range map[string]struct{ value, want string }{
		"an address":              {"postgresql://app:p%40ss%2F1@postgres:5432/app?sslmode=disable", "postgresql://app:NEW1@postgres:5432/app?sslmode=disable"},
		"no user name":            {"redis://:other@redis:6379/0", "redis://:NEW2@redis:6379/0"},
		"another host":            {"postgresql://app:p%40ss%2F1@example.com:5432/app", ""},
		"another password":        {"postgresql://app:secret@postgres:5432/app", ""},
		"no password":             {"postgresql://app@postgres:5432/app", ""},
		"a password inside a key": {"key-other-key", ""},
		"not an address":          {"p@ss/1 \x00", ""},
	} {
		if got := testAddress(test.value, databases); got != test.want {
			t.Errorf("%s: %q instead of %q", name, got, test.want)
		}
	}
}
