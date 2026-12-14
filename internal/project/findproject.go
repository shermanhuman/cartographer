package project

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/shermanhuman/cartographer/internal/fresh"
)

// FindProject returns the checkout to give `project add` for project name:
// among the checkouts in checkouts (the user config's [checkouts], values
// may start with ~) and two levels under roots, those whose working-tree
// .cartographer/repo.toml names project name, grouped by the project's
// anchor. Exactly one anchor: its anchor's checkout, else one member's.
// None, or two different anchors claiming the name: "".
func FindProject(ctx context.Context, name string, checkouts map[string]string, roots []string) string {
	var dirs []string
	for _, p := range checkouts {
		if p = filepath.Clean(fresh.ExpandHome(p)); isCheckout(p) && filepath.IsAbs(p) {
			dirs = append(dirs, p)
		}
	}
	for _, root := range roots {
		dirs = append(dirs, candidates(root)...)
	}
	slices.Sort(dirs)
	anchor := ""
	var members, anchors []string // checkouts naming the project; the anchor's own
	for _, dir := range slices.Compact(dirs) {
		self := Identify(ctx, dir)
		b, err := os.ReadFile(filepath.Join(dir, SettingsFile))
		if self == "" || err != nil {
			continue
		}
		s, err := ParseSettings(b, self)
		if err != nil || s.Project != name {
			continue
		}
		key := strings.ToLower(s.Anchor) // ParseSettings empties an anchor naming self
		if key == "" {
			key = strings.ToLower(self)
		}
		if anchor != "" && anchor != key {
			return ""
		}
		anchor = key
		members = append(members, dir)
		if strings.EqualFold(self, key) {
			anchors = append(anchors, dir)
		}
	}
	if len(anchors) > 0 {
		return best(anchors)
	}
	return best(members)
}

// NotRegistered is the error for project name, which isn't registered:
// it advises adding the checkout FindProject finds, into store db.
func NotRegistered(ctx context.Context, name, db string, checkouts map[string]string, roots []string) error {
	if co := FindProject(ctx, name, checkouts, roots); co != "" {
		return fmt.Errorf("project %s is not registered: run cartographer project add %s --db %s", name, shellQuote(co), shellQuote(db))
	}
	return fmt.Errorf("project %s is not registered, and no checkout names it: run cartographer project list", name)
}
