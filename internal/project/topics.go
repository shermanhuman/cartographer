package project

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"slices"
	"sort"
	"strings"
)

const topicMembership = "github-topic"

// Match Sugarhouse's project name grammar without narrowing legacy registrations.
var topicProject = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,49}$`)

func (r *Registration) MembershipSource() string {
	if r.Membership == topicMembership {
		return "GitHub topic project-" + r.Name + " via " + r.Anchor
	}
	return "anchor " + r.Anchor
}

// Restrict discovery to the authenticated user's repositories and memberships.
// Public topic search lets arbitrary strangers nominate code for a build.
func topicMembers(ctx context.Context, name, home string) ([]MemberSpec, error) {
	topic := "project-" + name
	raw, err := exec.CommandContext(ctx, "gh", "api", "--hostname", "github.com", "--paginate", "--slurp", "user/repos?per_page=100").Output()
	if err != nil {
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			if msg := lastLine(string(ee.Stderr)); msg != "" {
				err = fmt.Errorf("%w: %s", err, msg) // gh's own reason, e.g. HTTP 401: Bad credentials
			}
		}
		return nil, fmt.Errorf("cannot read topic %s with gh (check gh auth status): %w", topic, err)
	}
	var pages [][]struct {
		ID     int64    `json:"id"`
		Repo   string   `json:"full_name"`
		Topics []string `json:"topics"`
	}
	if err := json.Unmarshal(raw, &pages); err != nil {
		return nil, fmt.Errorf("reading GitHub repositories for %s: %w", topic, err)
	}
	foundHome := false
	seen := map[string]string{}
	var list []MemberSpec
	for _, page := range pages {
		if page == nil {
			return nil, fmt.Errorf("incomplete GitHub page for %s", topic)
		}
		for _, row := range page {
			if row.ID <= 0 || !ValidSlug(row.Repo) || row.Topics == nil {
				return nil, fmt.Errorf("incomplete GitHub repository data for %s", topic)
			}
			short := strings.ToLower(RepoName(row.Repo))
			if short == topic {
				if !strings.EqualFold(row.Repo, home) {
					return nil, fmt.Errorf("ambiguous project repositories %s and %s", home, row.Repo)
				}
				foundHome = true
				continue
			}
			if !slices.ContainsFunc(row.Topics, func(t string) bool { return strings.EqualFold(t, topic) }) {
				continue
			}
			if prev, ok := seen[short]; ok {
				if !strings.EqualFold(prev, row.Repo) {
					return nil, fmt.Errorf("%s includes %s and %s with the same repository name", topic, prev, row.Repo)
				}
				continue
			}
			seen[short] = row.Repo
			list = append(list, MemberSpec{Repo: row.Repo, githubID: row.ID})
		}
	}
	if !foundHome {
		return nil, fmt.Errorf("gh cannot see project repository %s, check GitHub access", home)
	}
	if len(list) == 0 {
		return nil, fmt.Errorf("no visible members for %s, check GitHub access and topics", topic)
	}
	sort.Slice(list, func(i, j int) bool { return strings.ToLower(list[i].Repo) < strings.ToLower(list[j].Repo) })
	return list, nil
}

// Candidate is a repository topic discovery found that isn't approved yet.
type Candidate struct {
	Repo     string `json:"repo"`
	GitHubID int64  `json:"github_id"`
}

// Replacement is a repository that took an approved member's name (owner
// aside) but is a different GitHub repository.
type Replacement struct {
	Old  string `json:"old"`
	New  string `json:"new"`
	From int64  `json:"from"`
	To   int64  `json:"to"`
}

// MembershipChange compares the approved members with what topic discovery
// found. Approval is by GitHub id; a name is the repository's name without
// its owner, as topicMembers treats two tagged repositories with one name.
type MembershipChange struct {
	Added    []Candidate   `json:"added,omitempty"`
	Replaced []Replacement `json:"replaced,omitempty"`
	Removed  []string      `json:"removed,omitempty"`
	// Approved is each found member whose GitHub id is approved, with the
	// name it has now. Kept is Approved plus the approved records of
	// replaced members, which stay until project add approves the new one.
	Approved []Member `json:"-"`
	Kept     []Member `json:"-"`
}

// Pending reports whether anything found waits for project add.
func (c MembershipChange) Pending() bool { return len(c.Added)+len(c.Replaced) > 0 }

// DiffMembers compares approved members with found ones (each carrying its
// GitHub id).
func DiffMembers(approved, found []Member) MembershipChange {
	var c MembershipChange
	byID := map[int64]int{}
	byName := map[string]int{}
	for i, a := range approved {
		if a.GitHubID != 0 {
			byID[a.GitHubID] = i
		}
		byName[strings.ToLower(RepoName(a.Repo))] = i
	}
	used := make([]bool, len(approved))
	// Every id match first: a renamed approved repository stays approved
	// even when a newcomer has taken its old name.
	byFound := make([]int, len(found))
	for j, f := range found {
		byFound[j] = -1
		if i, ok := byID[f.GitHubID]; ok && f.GitHubID != 0 && !used[i] {
			used[i], byFound[j] = true, i
		}
	}
	var replacedOld []int
	for j, f := range found {
		if i := byFound[j]; i >= 0 {
			m := approved[i]
			m.Repo, m.Branch = f.Repo, f.Branch // renamed or transferred: the same repository
			c.Approved = append(c.Approved, m)
			continue
		}
		if i, ok := byName[strings.ToLower(RepoName(f.Repo))]; ok && !used[i] {
			used[i] = true
			replacedOld = append(replacedOld, i)
			c.Replaced = append(c.Replaced, Replacement{Old: approved[i].Repo, New: f.Repo, From: approved[i].GitHubID, To: f.GitHubID})
			continue
		}
		c.Added = append(c.Added, Candidate{Repo: f.Repo, GitHubID: f.GitHubID})
	}
	for i, a := range approved {
		if !used[i] {
			c.Removed = append(c.Removed, a.Repo)
		}
	}
	c.Kept = append(c.Kept, c.Approved...)
	for _, i := range replacedOld {
		c.Kept = append(c.Kept, approved[i])
	}
	return c
}

// AwaitingReview lists the pending entries of c that reg doesn't approve
// yet: project add approves by writing the registration, before any
// refresh rewrites the state. reg is nil to list them all.
func AwaitingReview(reg *Registration, c *MembershipChange) []string {
	if c == nil {
		return nil
	}
	if reg == nil {
		reg = &Registration{}
		for _, r := range c.Replaced {
			reg.Members = append(reg.Members, Member{Repo: r.Old, GitHubID: r.From})
		}
	}
	approved := func(id int64) bool {
		for _, m := range reg.Members {
			if m.GitHubID == id {
				return true
			}
		}
		return false
	}
	var out []string
	for _, a := range c.Added {
		if !approved(a.GitHubID) {
			out = append(out, a.Repo+" (new)")
		}
	}
	for _, r := range c.Replaced {
		// Pending only while the record it would replace is still the approved one.
		if old, ok := reg.Member(r.Old); ok && old.GitHubID == r.From && !approved(r.To) {
			out = append(out, fmt.Sprintf("%s replaced by %s (GitHub id %d -> %d)", r.Old, r.New, r.From, r.To))
		}
	}
	return out
}

// reviewCommand is the command that reviews a topic project's members,
// runnable as pasted.
func reviewCommand(dir, db string) string {
	cmd := "cartographer project add " + shellQuote(dir)
	if db != "" {
		cmd += " --db " + shellQuote(db)
	}
	return cmd
}

// lastLine is the last non-blank line of s, trimmed.
func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}
