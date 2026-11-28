package project

import "testing"

func TestShellQuote(t *testing.T) {
	for in, want := range map[string]string{
		"/home/s/src/sales": "/home/s/src/sales",
		"/home/s/my dir/x":  "'/home/s/my dir/x'",
		"/tmp/it's":         `'/tmp/it'\''s'`,
		"<member checkout>": "'<member checkout>'",
	} {
		if got := shellQuote(in); got != want {
			t.Errorf("shellQuote(%q) = %s, want %s", in, got, want)
		}
	}
}
