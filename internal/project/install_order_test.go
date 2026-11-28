package project

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A fresh Elixir install runs erl, and mise keeps its own install dirs off
// the PATH that check sees, so Erlang is installed first and Elixir's
// install names it too, at the version mise has installed: a prefix pin
// (erlang 28) must not make the pair install a newer 28.x. Erlang's
// installed version is looked up only when Elixir still needs installing.
// Install and Env install alike.
func TestElixirInstallNamesErlang(t *testing.T) {
	for _, tc := range []struct {
		name, erlang string
		installed    []string // installed before the run
		want         []string // `mise install` argv, one per install
		latest       bool     // `mise latest` runs
	}{
		{"exact pin", "28.3.1", nil, []string{"erlang@28.3.1", "erlang@28.3.1 elixir@1.19.5-otp-28"}, true},
		{"prefix pin", "28", nil, []string{"erlang@28", "erlang@28.3.1 elixir@1.19.5-otp-28"}, true},
		{"only elixir missing", "28", []string{"erlang@28.3.1"}, []string{"erlang@28.3.1 elixir@1.19.5-otp-28"}, true},
		{"both installed", "28", []string{"erlang@28.3.1", "elixir@1.19.5-otp-28"}, nil, false},
	} {
		for _, via := range []string{"Install", "Env"} {
			t.Run(tc.name+"/"+via, func(t *testing.T) {
				dir := t.TempDir()
				log := filepath.Join(dir, "log")
				calls := filepath.Join(dir, "calls")
				for _, s := range tc.installed {
					os.WriteFile(filepath.Join(dir, "installed-"+s), nil, 0o644)
				}
				// A stand-in mise: nothing is installed until `install`, which
				// logs its tools; erlang@28 installs and resolves as 28.3.1;
				// bin-paths prints <dir>/<name>/bin, holding the tool's program.
				script := `#!/bin/sh
state=` + dir + `
echo "$1" >> ` + calls + `
norm() { case "$1" in erlang@28) echo erlang@28.3.1;; *) echo "$1";; esac; }
case "$1" in
where) [ -e "$state/installed-$(norm "$2")" ] || exit 1; echo "$state/$2";;
install) shift; echo "$*" >> ` + log + `; for t in "$@"; do touch "$state/installed-$(norm "$t")"; done;;
latest) [ -e "$state/installed-$(norm "$3")" ] || exit 1; v=$(norm "$3"); echo "${v#*@}";;
bin-paths) n=${2%%@*}; b=$n; [ "$n" = erlang ] && b=erl; mkdir -p "$state/$n/bin"; printf '#!/bin/sh\n' > "$state/$n/bin/$b"; chmod +x "$state/$n/bin/$b"; echo "$state/$n/bin";;
env) echo '{}';;
esac
`
				mise := filepath.Join(dir, "mise")
				if err := os.WriteFile(mise, []byte(script), 0o755); err != nil {
					t.Fatal(err)
				}
				m := &Mise{Bin: mise, Dir: dir}
				tools := []Tool{{"elixir", "1.19.5-otp-28"}, {"erlang", tc.erlang}}
				var err error
				if via == "Install" {
					err = m.Install(context.Background(), tools)
				} else {
					_, err = m.Env(context.Background(), tools)
				}
				if err != nil {
					t.Fatal(err)
				}
				raw, _ := os.ReadFile(log)
				var got []string
				if s := strings.TrimSpace(string(raw)); s != "" {
					got = strings.Split(s, "\n")
				}
				if strings.Join(got, "|") != strings.Join(tc.want, "|") {
					t.Errorf("installs %q, want %q", got, tc.want)
				}
				c, _ := os.ReadFile(calls)
				if ran := strings.Contains(string(c), "latest\n"); ran != tc.latest {
					t.Errorf("mise latest ran: %t, want %t (calls %q)", ran, tc.latest, c)
				}
			})
		}
	}
}
