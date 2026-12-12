package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Achneoder/warum/internal/gittest"
)

// ticketRepo is a repository whose commit names tracker items.
func ticketRepo(t *testing.T) *gittest.Repo {
	t.Helper()
	r := gittest.New(t)
	r.Write("src/billing.ts", "export function total(items) {", "  return items.reduce((s, i) => s + round(i, 'line'), 0);", "}")
	r.Commit("fix(billing): round per line item (PAY-12)\n\nAudit finding CU-86c1abc.")
	t.Chdir(r.Dir)
	return r
}

func TestTheTeamsTrackerLinksAreShownWithTheLine(t *testing.T) {
	r := ticketRepo(t)
	r.Write(".warum/links", "# Jira and ClickUp", `\bPAY-\d+\b https://acme.atlassian.net/browse/{id}`, `CU-([0-9a-z]+) https://app.clickup.com/t/{id}`)
	out, errOut, code := runCmd(t, "src/billing.ts:2", "--offline")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	for _, want := range []string{"Tickets, recognised by your tracker links", "PAY-12     https://acme.atlassian.net/browse/PAY-12", "CU-86c1abc https://app.clickup.com/t/86c1abc"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	out, _, _ = runCmd(t, "src/billing.ts:2", "--offline", "--json")
	var st struct {
		Tickets []struct{ ID, URL string }
	}
	if err := json.Unmarshal([]byte(out), &st); err != nil || len(st.Tickets) != 2 || st.Tickets[0].ID != "PAY-12" {
		t.Errorf("JSON tickets = %+v, %v", st.Tickets, err)
	}
}

func TestAPersonsOwnTrackerLinkComesFromGitConfig(t *testing.T) {
	r := ticketRepo(t)
	r.Git("config", "--add", "warum.link", `CU-([0-9a-z]+) https://app.clickup.com/t/{id}`)
	out, _, _ := runCmd(t, "src/billing.ts:2", "--offline")
	if !strings.Contains(out, "CU-86c1abc https://app.clickup.com/t/86c1abc") || strings.Contains(out, "PAY-12 ") {
		t.Errorf("output:\n%s", out)
	}
}

func TestBrokenTrackerLinksAreNamedAndSkipped(t *testing.T) {
	r := ticketRepo(t)
	r.Write(".warum/links", `PAY-\d+ https://{id}/browse`, `CU-([0-9a-z]+) https://app.clickup.com/t/{id}`)
	r.Git("config", "--add", "warum.link", "nonsense")
	out, _, code := runCmd(t, "src/billing.ts:2", "--offline")
	if code != 0 || !strings.Contains(out, "Ignored .warum/links line 1:") || !strings.Contains(out, "Ignored git config warum.link (value 1:") ||
		!strings.Contains(out, "CU-86c1abc") || strings.Contains(out, "PAY-12 ") {
		t.Errorf("output:\n%s", out)
	}
}

func TestATrackerLinksFileBehindASymlinkIsNotRead(t *testing.T) {
	r := ticketRepo(t)
	outside := filepath.Join(t.TempDir(), "links")
	if err := os.WriteFile(outside, []byte(`CU-([0-9a-z]+) https://app.clickup.com/t/{id}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(r.Dir, ".warum"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(r.Dir, ".warum", "links")); err != nil {
		t.Skip("no symlinks:", err)
	}
	out, _, _ := runCmd(t, "src/billing.ts:2", "--offline")
	if strings.Contains(out, "clickup") || !strings.Contains(out, "Ignored .warum/links: not a regular file") {
		t.Errorf("followed a link out of the repository:\n%s", out)
	}
}

func TestTheTrackerLinksFileIsNotARecord(t *testing.T) {
	r := ticketRepo(t)
	r.Write(".warum/links", `CU-([0-9a-z]+) https://app.clickup.com/t/{id}`)
	r.Commit("chore: tracker links")
	out, errOut, code := runCmd(t, "list")
	if code != 0 || strings.Contains(out+errOut, "links") {
		t.Errorf("list: exit %d\n%s%s", code, out, errOut)
	}
}

func TestTrackerLinksFromAllSourcesTogetherAreBounded(t *testing.T) {
	r := ticketRepo(t)
	for i := range 20 {
		r.Git("config", "--add", "warum.link", fmt.Sprintf(`Y%d-\d+ https://own.example/{id}`, i))
	}
	r.Write(".warum/links", `CU-([0-9a-z]+) https://app.clickup.com/t/{id}`) // the 21st link
	out, _, _ := runCmd(t, "src/billing.ts:2", "--offline")
	if !strings.Contains(out, "Using the first 20 tracker links") || strings.Contains(out, "clickup") {
		t.Errorf("output:\n%s", out)
	}
}
