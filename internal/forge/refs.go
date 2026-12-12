package forge

import (
	"regexp"
	"sort"
	"strconv"
	"strings"
)

var (
	mergeSubject  = regexp.MustCompile(`^Merge pull request #(\d{1,7})\b`)
	squashSubject = regexp.MustCompile(`\(#(\d{1,7})\)\s*$`)

	shortRef     = regexp.MustCompile(`#(\d{1,7})\b`)
	qualifiedRef = regexp.MustCompile(`([A-Za-z0-9_.-]+)/([A-Za-z0-9_.-]+)#(\d{1,7})\b`)
	urlRef       = regexp.MustCompile(`https://([A-Za-z0-9.-]+)/([A-Za-z0-9_.-]+)/([A-Za-z0-9_.-]+)/(?:issues|pulls?)/(\d{1,7})\b`)
	closingWord  = regexp.MustCompile(`(?i)\b(?:close[sd]?|fix(?:e[sd])?|resolve[sd]?):?\s+$`)
	htmlComment  = regexp.MustCompile(`(?s)<!--.*?-->`)
)

// PullNumberFromSubject recognises the subjects GitHub writes for merge
// commits ("Merge pull request #12 from ...") and squash merges
// ("Fix rounding (#12)").
func PullNumberFromSubject(subject string) (int, bool) {
	for _, re := range []*regexp.Regexp{mergeSubject, squashSubject} {
		if m := re.FindStringSubmatch(subject); m != nil {
			n, _ := strconv.Atoi(m[1])
			return n, n > 0
		}
	}
	return 0, false
}

// Ref is a reference to an issue or pull request.
type Ref struct {
	Number  int
	Closing bool // preceded by a closing keyword such as "fixes"
	Kind    RefKind
}

// RefKind says what a reference points to, where the syntax tells.
type RefKind int

const (
	// IssueOrPull is an issue or a pull request: on GitHub they share
	// numbers, and #12 may be either.
	IssueOrPull RefKind = iota
	// IssueRef is an issue (GitLab's #12).
	IssueRef
	// PullRef is a pull request (GitLab's !12).
	PullRef
)

// FindRefs lists the references in text that point into repo, in order of
// appearance, in GitHub's syntax (which Gitea and Forgejo share): #12,
// owner/name#12, and links to issues and pull requests on repo's host. References to other repositories are
// ignored: their content is not this repository's history.
func FindRefs(text string, repo Repo) []Ref {
	text = htmlComment.ReplaceAllString(text, "")
	var hits []refHit
	for _, m := range urlRef.FindAllStringSubmatchIndex(text, -1) {
		if strings.EqualFold(text[m[2]:m[3]], repo.Host) && repo.Same(text[m[4]:m[5]], text[m[6]:m[7]]) {
			hits = addRef(hits, text, m[0], text[m[8]:m[9]], IssueOrPull)
		}
	}
	for _, m := range qualifiedRef.FindAllStringSubmatchIndex(text, -1) {
		if repo.Same(text[m[2]:m[3]], text[m[4]:m[5]]) {
			hits = addRef(hits, text, m[0], text[m[6]:m[7]], IssueOrPull)
		}
	}
	for _, m := range shortRef.FindAllStringSubmatchIndex(text, -1) {
		if m[0] > 0 && isRefBlocker(text[m[0]-1]) {
			continue // part of a word, a qualified reference or an HTML entity
		}
		hits = addRef(hits, text, m[0], text[m[2]:m[3]], IssueOrPull)
	}
	return orderRefs(hits)
}

type refHit struct {
	pos int
	ref Ref
}

// addRef adds the reference numStr found at pos of text, closing if a
// closing keyword precedes it.
func addRef(hits []refHit, text string, pos int, numStr string, kind RefKind) []refHit {
	n, err := strconv.Atoi(numStr)
	if err != nil || n <= 0 {
		return hits
	}
	closing := closingWord.MatchString(text[max(0, pos-20):pos])
	return append(hits, refHit{pos, Ref{Number: n, Closing: closing, Kind: kind}})
}

// orderRefs orders references by position and merges duplicates.
func orderRefs(hits []refHit) []Ref {
	sort.SliceStable(hits, func(i, j int) bool { return hits[i].pos < hits[j].pos })
	type key struct {
		n    int
		kind RefKind
	}
	var refs []Ref
	index := map[key]int{}
	for _, h := range hits {
		k := key{h.ref.Number, h.ref.Kind}
		if i, ok := index[k]; ok {
			refs[i].Closing = refs[i].Closing || h.ref.Closing
			continue
		}
		index[k] = len(refs)
		refs = append(refs, h.ref)
	}
	return refs
}

func isRefBlocker(c byte) bool {
	return c == '_' || c == '/' || c == '&' || c == '#' || c == '!' || c == '-' ||
		('0' <= c && c <= '9') || ('a' <= c && c <= 'z') || ('A' <= c && c <= 'Z')
}
