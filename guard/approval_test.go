package guard

import (
	"context"
	"errors"
	"testing"
	"time"
)

const testHead = "1111111111111111111111111111111111111111"

var pushedAt = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

type fakeAPI struct {
	pr     PullRequest
	push   Push
	events []LabelEvent
	errs   map[string]error
}

func (f *fakeAPI) PullRequest(context.Context, int) (PullRequest, error) { return f.pr, f.errs["pr"] }

func (f *fakeAPI) LastPush(context.Context, string, string) (Push, error) {
	return f.push, f.errs["push"]
}

func (f *fakeAPI) LabelEvents(context.Context, int, string) ([]LabelEvent, error) {
	return f.events, f.errs["events"]
}

func approvedAPI() *fakeAPI {
	return &fakeAPI{
		pr: PullRequest{
			Number: 7, Author: "writer", HeadSHA: testHead, HeadRepo: "o/r", HeadRef: "b",
			Labels: []string{ApprovalLabel},
		},
		push:   Push{SHA: testHead, Actor: "pusher", At: pushedAt},
		events: []LabelEvent{{ID: 1, Added: true, Actor: "owner", ActorType: "User", At: pushedAt.Add(time.Second)}},
		errs:   map[string]error{},
	}
}

func TestApproval(t *testing.T) {
	const (
		approved    = "approved"
		rejected    = "rejected"    // 종료 코드 1
		undecidable = "undecidable" // 종료 코드 3
	)
	boom := errors.New("boom")
	cases := map[string]struct {
		change func(f *fakeAPI)
		want   string
	}{
		"approved":  {func(*fakeAPI) {}, approved},
		"no_label":  {func(f *fakeAPI) { f.pr.Labels = []string{"other"} }, rejected},
		"no_events": {func(f *fakeAPI) { f.events = nil }, rejected},
		"label_removed": {func(f *fakeAPI) {
			f.events = append(f.events, LabelEvent{ID: 2, Actor: "owner", ActorType: "User", At: pushedAt.Add(time.Minute)})
		}, rejected},
		// 같은 초의 이벤트는 ID가 큰 쪽이 마지막이다.
		"removed_same_second": {func(f *fakeAPI) {
			f.events = append([]LabelEvent{{ID: 2, Actor: "owner", ActorType: "User", At: f.events[0].At}}, f.events...)
		}, rejected},
		"bot_actor":          {func(f *fakeAPI) { f.events[0].ActorType = "Bot" }, rejected},
		"github_app":         {func(f *fakeAPI) { f.events[0].ViaApp = true }, rejected},
		"author":             {func(f *fakeAPI) { f.pr.Author = "owner" }, rejected},
		"author_case":        {func(f *fakeAPI) { f.pr.Author = "Owner" }, rejected},
		"last_pusher":        {func(f *fakeAPI) { f.push.Actor = "OWNER" }, rejected},
		"pushed_after_label": {func(f *fakeAPI) { f.push.At = pushedAt.Add(time.Hour) }, rejected},
		"same_second":        {func(f *fakeAPI) { f.events[0].At = pushedAt.Add(500 * time.Millisecond) }, rejected},
		"stale_head":         {func(f *fakeAPI) { f.pr.HeadSHA = "2222222222222222222222222222222222222222" }, undecidable},
		"activity_mismatch":  {func(f *fakeAPI) { f.push.SHA = "2222222222222222222222222222222222222222" }, undecidable},
		"no_author":          {func(f *fakeAPI) { f.pr.Author = "" }, undecidable},
		"no_head_repo":       {func(f *fakeAPI) { f.pr.HeadRepo = "" }, undecidable},
		"no_pusher":          {func(f *fakeAPI) { f.push.Actor = "" }, undecidable},
		"no_push_time":       {func(f *fakeAPI) { f.push.At = time.Time{} }, undecidable},
		"pr_error":           {func(f *fakeAPI) { f.errs["pr"] = boom }, undecidable},
		"events_error":       {func(f *fakeAPI) { f.errs["events"] = boom }, undecidable},
		"push_error":         {func(f *fakeAPI) { f.errs["push"] = boom }, undecidable},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			api := approvedAPI()
			c.change(api)
			approver, err := CheckApproval(context.Background(), api, 7, testHead)
			got := approved
			switch {
			case errors.Is(err, ErrNotApproved):
				got = rejected
			case err != nil:
				got = undecidable
			}
			if got != c.want || (got == approved) != (approver == "owner") {
				t.Fatalf("got %s (approver %q, err %v), want %s", got, approver, err, c.want)
			}
		})
	}
}
