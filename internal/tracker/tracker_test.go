package tracker

import (
	"fmt"
	"strings"
	"testing"
)

func mustLinks(t *testing.T, lines ...string) []Link {
	t.Helper()
	links, errs := ParseAll(lines)
	if len(errs) > 0 {
		t.Fatal(errs)
	}
	return links
}

func TestATrackerReferenceIsLinkedByTheTeamsPattern(t *testing.T) {
	links := mustLinks(t,
		`CU-([0-9a-z]+) https://app.clickup.com/t/{id}`,
		`\b(?:SHOP|PAY)-\d+\b https://acme.atlassian.net/browse/{id}`,
	)
	got := Find("fix(billing): round per line (PAY-12)\n\nSee CU-86c1abc and PAY-12 again; SHOPPING-3 is no key.", links)
	want := []Item{
		{ID: "PAY-12", URL: "https://acme.atlassian.net/browse/PAY-12"},
		{ID: "CU-86c1abc", URL: "https://app.clickup.com/t/86c1abc"},
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("Find = %v, want %v", got, want)
	}
}

func TestLinksThatCouldLeadElsewhereAreRefused(t *testing.T) {
	for _, line := range []string{
		`CU-\w+ https://{id}/t`,                   // the reference would choose the host
		`CU-\w+ https://{id}.clickup.com/t`,       // or part of it
		`CU-\w+ http://app.clickup.com/t/{id}`,    // not https
		`CU-\w+ javascript:alert('{id}')`,         // not a web link
		`CU-\w+ https://u:p@app.clickup.com/{id}`, // credentials in the link
		`CU-\w+ https://app.clickup.com/t/`,       // no {id}
		`CU-\w+ https://app.clickup.com/{id}/{id}`,
		`x* https://app.clickup.com/t/{id}`,         // matches empty text
		`(CU)-(\w+) https://app.clickup.com/t/{id}`, // which group?
		`CU-( https://app.clickup.com/t/{id}`,
		`CU-\w+`,
		strings.Repeat("a", maxPatternLen+1) + ` https://app.clickup.com/t/{id}`,
	} {
		if _, err := Parse(line); err == nil {
			t.Errorf("accepted %q", line)
		}
	}
}

func TestOnlyPlainKeysFromTextGoIntoALink(t *testing.T) {
	links := mustLinks(t, `CU-(\S+) https://app.clickup.com/t/{id}`)
	got := Find("CU-a/../../admin CU-a?x=1 CU-a#frag CU-%2e CU-"+strings.Repeat("a", maxIDLen)+" CU-ok.1", links)
	if len(got) != 1 || got[0].URL != "https://app.clickup.com/t/ok.1" {
		t.Errorf("Find = %v; want only CU-ok.1", got)
	}
}

func TestReferencesAreListedOnceAndAtMostTen(t *testing.T) {
	links := mustLinks(t, `T-\d+ https://t.example/{id}`, `T-\d+ https://other.example/{id}`)
	var b strings.Builder
	for i := range 15 {
		fmt.Fprintf(&b, "T-%d T-%d ", i, i)
	}
	got := Find(b.String(), links)
	if len(got) != maxItems || got[0].ID != "T-0" || got[9].ID != "T-9" || !strings.HasPrefix(got[0].URL, "https://t.example/") {
		t.Errorf("Find = %v", got)
	}
}

func TestParseAllNamesTheLinesItIgnores(t *testing.T) {
	links, errs := ParseAll([]string{"# Jira", "", `SHOP-\d+ https://acme.atlassian.net/browse/{id}`, "nonsense"})
	if len(links) != 1 || len(errs) != 1 || !strings.HasPrefix(errs[0].Error(), "line 4:") {
		t.Errorf("links %d, errs %v", len(links), errs)
	}
	many := make([]string, maxLinks+3)
	for i := range many {
		many[i] = fmt.Sprintf(`K%d-\d+ https://k.example/{id}`, i)
	}
	if links, errs := ParseAll(many); len(links) != maxLinks || len(errs) != 1 {
		t.Errorf("links %d, errs %v", len(links), errs)
	}
}

func TestAKeyThatIsNoPlainNameIsNotLinked(t *testing.T) {
	links := mustLinks(t, `CU-([\w.]*) https://app.clickup.com/t/{id}`)
	if got := Find("CU-.. CU- CU-.hidden", links); len(got) != 0 {
		t.Errorf("Find = %v", got)
	}
}
