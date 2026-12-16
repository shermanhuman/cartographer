package project

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// checkout makes a git checkout at dir with origin github.com/slug and,
// when toml isn't empty, that .cartographer/repo.toml in its working tree.
func checkout(t *testing.T, dir, slug, toml string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dir, SettingsDir), 0o755); err != nil {
		t.Fatal(err)
	}
	runGit(t, dir, "init", "-q")
	runGit(t, dir, "remote", "add", "origin", "https://github.com/"+slug)
	if toml != "" {
		if err := os.WriteFile(filepath.Join(dir, SettingsFile), []byte(toml), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestFindProject(t *testing.T) {
	ctx := context.Background()
	const anchor, member, other = `project = "shop"` + "\n", `project = "shop"` + "\nanchor = \"acme/shop\"\n", `project = "shop"` + "\n"

	t.Run("anchor beats member and its own linked worktree", func(t *testing.T) {
		root := filepath.Join(t.TempDir(), "git hub")
		shop := checkout(t, filepath.Join(root, "shop"), "acme/shop", anchor)
		checkout(t, filepath.Join(root, "sales"), "acme/sales", member)
		runGit(t, shop, "-c", "commit.gpgsign=false", "commit", "-q", "--allow-empty", "-m", "x")
		// The worktree's path is the shortest, and its .cartographer is the anchor's.
		runGit(t, shop, "worktree", "add", "-q", filepath.Join(root, "s"))
		if err := os.MkdirAll(filepath.Join(root, "s", SettingsDir), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "s", SettingsFile), []byte(anchor), 0o644); err != nil {
			t.Fatal(err)
		}
		if got := FindProject(ctx, "shop", nil, []string{root}); got != shop {
			t.Errorf("got %q, want %q", got, shop)
		}
	})

	t.Run("only a member checked out", func(t *testing.T) {
		root := filepath.Join(t.TempDir(), "git hub")
		sales := checkout(t, filepath.Join(root, "acme", "sales"), "acme/sales", member)
		checkout(t, filepath.Join(root, "acme", "misc"), "acme/misc", `project = "misc"`+"\n")
		if got := FindProject(ctx, "shop", nil, []string{root}); got != sales {
			t.Errorf("got %q, want %q", got, sales)
		}
	})

	t.Run("no checkout names the project", func(t *testing.T) {
		root := filepath.Join(t.TempDir(), "git hub")
		checkout(t, filepath.Join(root, "misc"), "acme/misc", `project = "misc"`+"\n")
		checkout(t, filepath.Join(root, "bare"), "acme/bare", "")
		if got := FindProject(ctx, "shop", nil, []string{root}); got != "" {
			t.Errorf("got %q, want none", got)
		}
	})

	t.Run("two anchors claim the name", func(t *testing.T) {
		root := filepath.Join(t.TempDir(), "git hub")
		checkout(t, filepath.Join(root, "shop"), "acme/shop", anchor)
		checkout(t, filepath.Join(root, "other"), "acme/other", other)
		if got := FindProject(ctx, "shop", nil, []string{root}); got != "" {
			t.Errorf("got %q, want none", got)
		}
	})

	t.Run("a [checkouts] entry outside the roots", func(t *testing.T) {
		base := filepath.Join(t.TempDir(), "my code")
		shop := checkout(t, filepath.Join(base, "elsewhere", "deep", "shop"), "acme/shop", anchor)
		root := filepath.Join(base, "roots")
		checkout(t, filepath.Join(root, "sales"), "acme/sales", member)
		got := FindProject(ctx, "shop", map[string]string{"acme/shop": shop + "/"}, []string{root})
		if got != shop {
			t.Errorf("got %q, want %q", got, shop)
		}
	})
}
