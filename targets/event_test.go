package targets

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/bot-loop/deploy-check/run"
)

var (
	shaA = strings.Repeat("a", 40)
	shaB = strings.Repeat("b", 40)
)

func push() PushEvent {
	return PushEvent{
		Repository: "example/deploy-config", Ref: "refs/heads/main", Before: shaA, After: shaB,
		Commits: 1, Changed: []string{"apps/orders/values.yaml"},
	}
}

func TestPlan(t *testing.T) {
	r := testRules(t)
	for name, tc := range map[string]struct {
		edit     func(*PushEvent)
		services []string
		ignored  string
	}{
		"changed_file":     {func(*PushEvent) {}, []string{"orders"}, ""},
		"name_case":        {func(e *PushEvent) { e.Repository = "Example/Deploy-Config" }, []string{"orders"}, ""},
		"other_repository": {func(e *PushEvent) { e.Repository = "attacker/deploy-config" }, nil, RepositoryNotAllowed},
		"other_branch":     {func(e *PushEvent) { e.Ref = "refs/heads/dev" }, nil, OtherBranch},
		"tag":              {func(e *PushEvent) { e.Ref = "refs/tags/main" }, nil, OtherBranch},
		"created":          {func(e *PushEvent) { e.Created = true }, nil, BranchEvent},
		"deleted":          {func(e *PushEvent) { e.Deleted = true }, nil, BranchEvent},
		"no_matching_file": {func(e *PushEvent) { e.Changed = []string{"README.md"} }, nil, NoMatchingFile},
		"truncated_commits": {func(e *PushEvent) { e.Commits, e.Changed = 2048, nil },
			[]string{"demo", "orders"}, ""},
		"below_limit": {func(e *PushEvent) { e.Commits, e.Changed = 2047, nil }, nil, NoMatchingFile},
		"forced":      {func(e *PushEvent) { e.Forced, e.Changed = true, nil }, []string{"demo", "orders"}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			e := push()
			tc.edit(&e)
			services, ignored := r.Plan(e)
			var names []string
			for _, s := range services {
				names = append(names, s.Service)
			}
			if !slices.Equal(names, tc.services) || ignored.Reason != tc.ignored {
				t.Errorf("services = %v, ignored = %+v", names, ignored)
			}
		})
	}
}

func eventJSON(before, after string) string {
	return `{"repository":{"full_name":"example/deploy-config","url":"http://attacker.invalid"},` +
		`"ref":"refs/heads/main","before":"` + before + `","after":"` + after + `",` +
		`"created":false,"deleted":false,"forced":false,` +
		`"commits":[{"added":["a"],"modified":["m"],"removed":["r"]},{"added":[],"modified":["n"],"removed":[]}]}`
}

func TestParsePushEvent(t *testing.T) {
	e, err := ParsePushEvent([]byte(eventJSON(shaA, shaB)))
	if err != nil || e.Commits != 2 || !slices.Equal(e.Changed, []string{"a", "m", "r", "n"}) ||
		e.Before != shaA || e.After != shaB || e.Repository != "example/deploy-config" {
		t.Fatalf("event = %+v, err = %v", e, err)
	}
	long := strings.Repeat("c", 64)
	if _, err := ParsePushEvent([]byte(eventJSON(long, long))); err != nil {
		t.Errorf("sha-256: %v", err)
	}
	full := eventJSON(shaA, shaB)
	for _, field := range []string{"repository", "ref", "before", "after", "created", "deleted", "forced", "commits"} {
		t.Run("no_"+field, func(t *testing.T) {
			body := strings.Replace(full, `"`+field+`":`, `"x_`+field+`":`, 1)
			if _, err := ParsePushEvent([]byte(body)); !errors.Is(err, run.ErrInput) {
				t.Errorf("err = %v", err)
			}
		})
	}
	if _, err := ParsePushEvent([]byte("{")); !errors.Is(err, run.ErrInput) {
		t.Errorf("err = %v", err)
	}
}

func TestPlanRejectsBadSHA(t *testing.T) {
	for _, bad := range []string{"main", strings.Repeat("a", 39), strings.Repeat("a", 41), strings.Repeat("A", 40), shaA + "&x=1"} {
		for _, body := range []string{eventJSON(bad, shaB), eventJSON(shaA, bad)} {
			if _, err := ParsePushEvent([]byte(body)); !errors.Is(err, run.ErrInput) {
				t.Errorf("sha %q: err = %v", bad, err)
			}
		}
	}
}
