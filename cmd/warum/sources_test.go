package main

import (
	"strings"
	"testing"

	"github.com/Achneoder/warum/internal/forge"
	"github.com/Achneoder/warum/internal/story"
)

func TestTheSourcesOfAReasonNameThePullRequestThatIntegratedTheLinesOne(t *testing.T) {
	st := &story.Story{Origin: &story.Origin{Commit: "abc"},
		PullRequest:  &forge.PullRequest{Number: 12, URL: "https://x/pull/12"},
		IntegratedBy: &forge.PullRequest{Number: 200, URL: "https://x/pull/200"},
		Issues:       []story.LinkedIssue{{Issue: forge.Issue{URL: "https://x/issues/7"}, Closes: true}}}
	got := strings.Join(sourcesOf(st, &session{}), " ")
	if got != "commit abc https://x/pull/12 https://x/pull/200 https://x/issues/7" {
		t.Errorf("sources = %s", got)
	}
}
