package project

import "testing"

func TestShellQuote(t *testing.T) {
	for in, want := range map[string]string{
		"/home/s/src/sales": "/home/s/src/sales",
		"/home/s/my dir/x":  "'/home/s/my dir/x'",
		"/tmp/it's":         `'/tmp/it'\''s'`,
		"<member checkout>": "'<member checkout>'",
		"/tmp/a>b":          "'/tmp/a>b'",
		"":                  "''",
	} {
		if got := shellQuote(in); got != want {
			t.Errorf("shellQuote(%q) = %s, want %s", in, got, want)
		}
	}
}

func TestCloneCommandQuotesItsDestination(t *testing.T) {
	if got, want := CloneCommand("acme/shop", []string{"/home/u/my code"}), "git clone https://github.com/acme/shop '/home/u/my code/shop'"; got != want {
		t.Errorf("CloneCommand = %s, want %s", got, want)
	}
	// No roots: ~/github, expanded, since sh leaves a quoted ~ alone.
	home := t.TempDir() + "/my home"
	t.Setenv("HOME", home)
	if got, want := CloneCommand("acme/shop", nil), "git clone https://github.com/acme/shop '"+home+"/github/shop'"; got != want {
		t.Errorf("CloneCommand without roots = %s, want %s", got, want)
	}
}
