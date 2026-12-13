package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Achneoder/warum/internal/forge"
	"github.com/Achneoder/warum/internal/gittest"
	"github.com/Achneoder/warum/internal/history"
)

func TestParseTarget(t *testing.T) {
	ok := map[string]struct {
		path string
		line int
	}{
		"a.go:12":           {"a.go", 12},
		"dir/with:colon:3":  {"dir/with:colon", 3},
		`C:\repo\file.go:7`: {`C:\repo\file.go`, 7},
	}
	for in, want := range ok {
		p, l, err := parseTarget(in)
		if err != nil || p != want.path || l != want.line {
			t.Errorf("parseTarget(%q) = %q, %d, %v", in, p, l, err)
		}
	}
	for _, in := range []string{"a.go", "a.go:", "a.go:0", "a.go:-1", "a.go:x", ":3"} {
		if _, _, err := parseTarget(in); err == nil {
			t.Errorf("parseTarget(%q) accepted", in)
		}
	}
}

func TestFlagsMayFollowTheTarget(t *testing.T) {
	fs := flag.NewFlagSet("t", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "")
	pos, err := parseInterspersed(fs, []string{"a.go:1", "--json"})
	if err != nil || !*asJSON || len(pos) != 1 || pos[0] != "a.go:1" {
		t.Errorf("pos = %v, json = %v, err = %v", pos, *asJSON, err)
	}
}

func TestEverythingAfterTheFlagTerminatorIsPositional(t *testing.T) {
	for _, tc := range []struct {
		args   []string
		pos, m string
		asJSON bool
	}{
		{[]string{"--", "-a.go", "-b.go"}, "-a.go -b.go", "", false},
		{[]string{"x", "--json", "--", "--json", "-m"}, "x --json -m", "", true},
		{[]string{"--json", "--", "-a.go"}, "-a.go", "", true},
		// "--" as the value of a flag ends nothing.
		{[]string{"-m", "--", "x", "--json"}, "x", "--", true},
		{[]string{"-m=--", "--", "-x"}, "-x", "--", false},
		{[]string{"-m", "m", "--", "-x", "--json"}, "-x --json", "m", false},
		// A value that looks like a flag is still a value.
		{[]string{"-m", "-m", "--", "412", "--json"}, "412 --json", "-m", false},
		{[]string{"-m", "--json", "--json"}, "", "--json", true},
	} {
		fs := flag.NewFlagSet("t", flag.ContinueOnError)
		asJSON := fs.Bool("json", false, "")
		m := fs.String("m", "", "")
		pos, err := parseInterspersed(fs, tc.args)
		if err != nil || strings.Join(pos, " ") != tc.pos || *m != tc.m || *asJSON != tc.asJSON {
			t.Errorf("%q: pos = %q, m = %q, json = %v, err = %v", tc.args, pos, *m, *asJSON, err)
		}
	}
}

func TestLocateRejectsPathsOutsideTheRepository(t *testing.T) {
	r := gittest.New(t)
	r.Write("inside.txt", "x")
	r.Commit("init")
	t.Chdir(r.Dir)

	if _, rel, err := locate(context.Background(), "inside.txt"); err != nil || rel != "inside.txt" {
		t.Errorf("inside: %q, %v", rel, err)
	}
	for _, p := range []string{"../outside.txt", ".", filepath.Join(r.Dir, "..", "x")} {
		if _, rel, err := locate(context.Background(), p); err == nil {
			t.Errorf("locate(%q) = %q, want an error", p, rel)
		}
	}
}

func TestLocateResolvesPathsFromSubdirectories(t *testing.T) {
	r := gittest.New(t)
	r.Write("src/deep/a.go", "package deep")
	r.Commit("init")
	t.Chdir(filepath.Join(r.Dir, "src"))
	if _, rel, err := locate(context.Background(), "deep/a.go"); err != nil || rel != "src/deep/a.go" {
		t.Errorf("rel = %q, %v", rel, err)
	}
}

func TestNewProviderNeverUsesTheTokenForOtherHosts(t *testing.T) {
	t.Setenv("GH_TOKEN", "s3cret")
	r := gittest.New(t)
	r.Write("a", "a")
	r.Commit("init")
	g, err := history.Open(context.Background(), r.Dir)
	if err != nil {
		t.Fatal(err)
	}
	r.Git("remote", "add", "origin", "https://github.com/acme/shop.git")
	if p, notes := newProvider(context.Background(), g, true); p == nil || len(notes) != 0 {
		t.Fatalf("github.com remote: provider = %v, notes = %v", p, notes)
	}
	for _, url := range []string{
		"https://evil.example/acme/shop.git",
		"https://github.com.evil.example/acme/shop.git",
		"git@gitlab.example.com:acme/shop.git",
	} {
		r.Git("remote", "set-url", "origin", url)
		if p, notes := newProvider(context.Background(), g, true); p != nil || len(notes) != 1 {
			t.Errorf("remote %s: provider = %v, notes = %v", url, p, notes)
		}
	}
}

func TestTheGitLabHintNamesOnlyPlainHosts(t *testing.T) {
	r := gittest.New(t)
	r.Write("a", "a")
	r.Commit("init")
	g, err := history.Open(context.Background(), r.Dir)
	if err != nil {
		t.Fatal(err)
	}
	r.Git("remote", "add", "origin", "git@git.example.com:acme/shop.git")
	if _, notes := newProvider(context.Background(), g, true); len(notes) != 1 || !strings.Contains(notes[0], "git config --global --add warum.gitlab git.example.com") {
		t.Errorf("notes = %v", notes)
	}
	for _, url := range []string{"git@evil.example;echo hacked:acme/shop.git", "git@localhost:acme/shop.git"} {
		r.Git("remote", "set-url", "origin", url)
		if _, notes := newProvider(context.Background(), g, true); len(notes) != 1 || strings.Contains(notes[0], "git config") {
			t.Errorf("%s: notes = %v", url, notes)
		}
	}
}

func TestGiteaInstancesAreCodebergGiteaComAndThoseTheUserNamed(t *testing.T) {
	r := gittest.New(t)
	r.Write("a", "a")
	r.Commit("init")
	g, err := history.Open(context.Background(), r.Dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(r.Dir)
	isGitea := func(url string) bool {
		r.Git("remote", "set-url", "origin", url)
		p, _ := newProvider(context.Background(), g, true)
		_, ok := p.(*forge.Gitea)
		return ok
	}
	r.Git("remote", "add", "origin", "https://codeberg.org/acme/shop.git")
	for _, url := range []string{"https://codeberg.org/acme/shop.git", "git@gitea.com:acme/shop.git"} {
		if !isGitea(url) {
			t.Errorf("%s is not served by Gitea", url)
		}
	}
	r.Git("config", "warum.gitea", "git.example.com")
	if isGitea("https://git.example.com/acme/shop.git") {
		t.Error("a repository named its own Gitea instance")
	}
	global := filepath.Join(t.TempDir(), "gitconfig")
	if err := os.WriteFile(global, []byte("[warum]\n\tgitea = git.example.com\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", global)
	if !isGitea("https://git.example.com/acme/shop.git") {
		t.Error("an instance the user named is not served by Gitea")
	}
}

func TestBitbucketIsBitbucketOrgOnly(t *testing.T) {
	r := gittest.New(t)
	r.Write("a", "a")
	r.Commit("init")
	g, err := history.Open(context.Background(), r.Dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("BITBUCKET_TOKEN", "s3cret")
	r.Git("remote", "add", "origin", "git@bitbucket.org:acme/shop.git")
	if p, notes := newProvider(context.Background(), g, true); len(notes) != 0 {
		t.Errorf("bitbucket.org: notes = %v", notes)
	} else if _, ok := p.(*forge.Bitbucket); !ok {
		t.Errorf("bitbucket.org is served by %T", p)
	}
	for _, url := range []string{"https://bitbucket.example.com/scm/acme/shop.git", "https://bitbucket.org.evil.example/acme/shop.git"} {
		r.Git("remote", "set-url", "origin", url)
		if p, _ := newProvider(context.Background(), g, true); p != nil {
			t.Errorf("%s is served by %T", url, p)
		}
	}
}

func TestGitLabInstancesAreThoseTheUserNamed(t *testing.T) {
	r := gittest.New(t)
	r.Write("a", "a")
	r.Commit("init")
	g, err := history.Open(context.Background(), r.Dir)
	if err != nil {
		t.Fatal(err)
	}
	isGitLab := func(url string) bool {
		r.Git("remote", "set-url", "origin", url)
		p, _ := newProvider(context.Background(), g, true)
		_, ok := p.(*forge.GitLab)
		return ok
	}
	r.Git("remote", "add", "origin", "https://gitlab.com/acme/shop.git")
	if !isGitLab("git@gitlab.com:acme/backend/shop.git") {
		t.Error("gitlab.com is not served by GitLab")
	}
	// A repository's own configuration travels with it: it cannot name a
	// host to send a token to.
	t.Chdir(r.Dir)
	r.Git("config", "warum.gitlab", "git.example.com")
	if isGitLab("https://git.example.com/acme/shop.git") {
		t.Error("a repository named its own GitLab instance")
	}
	global := filepath.Join(t.TempDir(), "gitconfig")
	if err := os.WriteFile(global, []byte("[warum]\n\tgitlab = git.example.com\n\tgitlab = -evil\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", global)
	if !isGitLab("https://git.example.com/acme/shop.git") {
		t.Error("an instance the user named is not served by GitLab")
	}
	if isGitLab("https://git.example.com.evil.example/acme/shop.git") {
		t.Error("a look-alike host is served by GitLab")
	}
}

func TestRunExplainsALineOffline(t *testing.T) {
	r := gittest.New(t)
	r.Write("billing.ts", `const total = items.reduce((s, i) => s + round(i, "line"), 0)`)
	r.Commit("fix(billing): round per line item\n\nThe tax authority rounds per line.")
	r.Write("billing.ts", `const total = items.reduce((s, i) => s + round(i, 'line'), 0);`)
	r.Commit("style: prettier")
	t.Chdir(r.Dir)

	var out, errOut bytes.Buffer
	if code := run(context.Background(), []string{"billing.ts:1", "--offline"}, &out, &errOut); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut.String())
	}
	for _, want := range []string{"fix(billing): round per line item", "The tax authority rounds per line.", "style: prettier (reformatted)"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %q in:\n%s", want, out.String())
		}
	}
	if strings.Contains(out.String(), "remote") {
		t.Errorf("--offline must not consult the code host at all:\n%s", out.String())
	}

	out.Reset()
	if code := run(context.Background(), []string{"--json", "--offline", "billing.ts:1"}, &out, &errOut); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut.String())
	}
	var st struct {
		Origin  struct{ Subject string }
		Skipped []struct{ Reason string }
	}
	if err := json.Unmarshal(out.Bytes(), &st); err != nil || st.Origin.Subject != "fix(billing): round per line item" || len(st.Skipped) != 1 {
		t.Errorf("json = %s (%v)", out.String(), err)
	}
}

func TestRunUsageErrors(t *testing.T) {
	var out, errOut bytes.Buffer
	cases := map[string][]string{
		"no target":    {},
		"two targets":  {"a:1", "b:2"},
		"no line":      {"a.go"},
		"unknown flag": {"--nope", "a:1"},
		"bad line":     {"a.go:x"},
	}
	for name, args := range cases {
		if code := run(context.Background(), args, &out, &errOut); code != 2 {
			t.Errorf("%s: exit %d, want 2", name, code)
		}
	}
}

func TestRunRejectsRevisionsThatLookLikeOptions(t *testing.T) {
	r := gittest.New(t)
	r.Write("a.txt", "a")
	r.Commit("init")
	t.Chdir(r.Dir)
	var out, errOut bytes.Buffer
	code := run(context.Background(), []string{"--offline", "--rev=--output=" + filepath.Join(r.Dir, "pwned"), "a.txt:1"}, &out, &errOut)
	if code != 1 {
		t.Errorf("exit %d", code)
	}
	if _, err := os.Stat(filepath.Join(r.Dir, "pwned")); err == nil {
		t.Error("an option smuggled in as a revision was executed")
	}
}

func TestVersion(t *testing.T) {
	var out bytes.Buffer
	if code := run(context.Background(), []string{"--version"}, &out, io.Discard); code != 0 || !strings.HasPrefix(out.String(), "warum ") {
		t.Errorf("exit %d, %q", code, out.String())
	}
}

func TestRunExplainsALineInADeletedDirectoryAtAnOlderRevision(t *testing.T) {
	r := gittest.New(t)
	r.Write("gone/f.ts", "const reason = 'kept for the audit trail'")
	r.Commit("feat: add f")
	r.Git("rm", "-q", "-r", "gone")
	r.Commit("chore: remove gone")
	t.Chdir(r.Dir)

	var out, errOut bytes.Buffer
	if code := run(context.Background(), []string{"--offline", "--rev", "HEAD~1", "gone/f.ts:1"}, &out, &errOut); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut.String())
	}
	if !strings.Contains(out.String(), "feat: add f") {
		t.Errorf("output:\n%s", out.String())
	}
}

func TestErrorsAreSanitized(t *testing.T) {
	var buf bytes.Buffer
	printErr(&buf, "warum check:", errors.New("evil\x1b]52;c;ZXZpbA==\x07.txt is not inside the repository"))
	if got := buf.String(); got != "warum check: evil]52;c;ZXZpbA==.txt is not inside the repository\n" {
		t.Errorf("got %q", got)
	}
}

func TestLocateIsFastForDeeplyNestedMissingPaths(t *testing.T) {
	r := gittest.New(t)
	r.Write("a.txt", "x")
	r.Commit("init")
	t.Chdir(r.Dir)
	start := time.Now()
	_, _, _ = locate(context.Background(), strings.Repeat("a/", 50000)+"x.ts")
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("took %v", d)
	}
}
