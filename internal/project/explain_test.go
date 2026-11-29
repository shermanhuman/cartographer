package project_test

import (
	"context"
	"strings"
	"testing"
)

// gen is a generated explanation file about about.
func gen(kind, id, about string) string {
	return `{"annotations":[{"kind":"` + kind + `","id":"` + id + `","about":"` + about + `","title":"t","summary":"Takes orders.",` +
		`"generated":{"by":"cartographer:explain","at":"2026-12-01","snapshot":"s0","fingerprints":{}}}]}`
}

// A generated explanation committed to a member reaches the snapshot with
// status generated; a malformed one and one repeating an id are skipped
// with notes, and the build still succeeds.
func TestGeneratedExplanationsReachTheSnapshot(t *testing.T) {
	x := newH(t)
	_, sales, _ := x.world()
	x.push("admin", map[string]string{
		".cartographer/annotations/notes.json":                 `{"annotations":[{"kind":"note","id":"hand","title":"Hand"}]}`,
		".cartographer/annotations/generated/summary_a.json":   gen("summary", "summary:admin:Admin", "admin:Admin"),
		".cartographer/annotations/generated/broken.json":      `{"annotations":[`,
		".cartographer/annotations/generated/dup-of-hand.json": gen("summary", "hand", "admin:Admin"),
	})
	x.push("sales", map[string]string{
		".cartographer/annotations/generated/dup.json": gen("summary", "summary:admin:Admin", "admin:Admin"),
	})
	x.register(sales)
	res, err := x.runner().Cycle(context.Background(), "shop", true)
	if err != nil {
		t.Fatal(err)
	}
	var status string
	if err := x.s.DB.QueryRow(`SELECT status FROM annotations WHERE snapshot_id = ? AND id = 'summary:admin:Admin'`, res.Snapshot).Scan(&status); err != nil {
		t.Fatalf("generated explanation not in the snapshot: %v", err)
	}
	if status != "generated" {
		t.Fatalf("status %q, want generated", status)
	}
	rows, err := x.s.DB.Query(`SELECT repo, file, message FROM notes WHERE snapshot_id = ? AND kind = 'explanation_skipped' ORDER BY repo, file`, res.Snapshot)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for rows.Next() {
		var repo, file, msg string
		rows.Scan(&repo, &file, &msg)
		got = append(got, repo+" "+file+" "+msg)
	}
	rows.Close()
	want := []string{"broken.json", `dup-of-hand.json skipped: duplicate annotation id "hand"`, `sales .cartographer/annotations/generated/dup.json`}
	if len(got) != 3 {
		t.Fatalf("notes %q", got)
	}
	for i, w := range want {
		if !strings.Contains(got[i], w) {
			t.Errorf("note %d %q lacks %q", i, got[i], w)
		}
	}
}
