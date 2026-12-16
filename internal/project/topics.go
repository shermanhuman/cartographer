package project

import (
	"context"
	"encoding/json"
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
