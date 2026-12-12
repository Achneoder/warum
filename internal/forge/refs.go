package forge

import (
	"regexp"
	"strconv"
)

var (
	mergeSubject  = regexp.MustCompile(`^Merge pull request #(\d{1,7})\b`)
	squashSubject = regexp.MustCompile(`\(#(\d{1,7})\)\s*$`)

	shortRef     = regexp.MustCompile(`#(\d{1,7})\b`)
	qualifiedRef = regexp.MustCompile(`([A-Za-z0-9_.-]+)/([A-Za-z0-9_.-]+)#(\d{1,7})\b`)
	urlRef       = regexp.MustCompile(`https://github\.com/([A-Za-z0-9_.-]+)/([A-Za-z0-9_.-]+)/(?:issues|pull)/(\d{1,7})\b`)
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
}

// FindRefs lists the references in text that point into repo, in order of
// appearance. References to other repositories are ignored: their content is
// not this repository's history.
func FindRefs(text string, repo Repo) []Ref {
	text = htmlComment.ReplaceAllString(text, "")
	type hit struct {
		pos int
		ref Ref
	}
	var hits []hit
	add := func(pos int, numStr string) {
		n, err := strconv.Atoi(numStr)
		if err != nil || n <= 0 {
			return
		}
		closing := closingWord.MatchString(text[max(0, pos-20):pos])
		hits = append(hits, hit{pos, Ref{Number: n, Closing: closing}})
	}

	for _, m := range urlRef.FindAllStringSubmatchIndex(text, -1) {
		if repo.Same(text[m[2]:m[3]], text[m[4]:m[5]]) {
			add(m[0], text[m[6]:m[7]])
		}
	}
	for _, m := range qualifiedRef.FindAllStringSubmatchIndex(text, -1) {
		if repo.Same(text[m[2]:m[3]], text[m[4]:m[5]]) {
			add(m[0], text[m[6]:m[7]])
		}
	}
	for _, m := range shortRef.FindAllStringSubmatchIndex(text, -1) {
		if m[0] > 0 && isRefBlocker(text[m[0]-1]) {
			continue // part of a word, a qualified reference or an HTML entity
		}
		add(m[0], text[m[2]:m[3]])
	}

	// Order by position, merge duplicates.
	for i := 1; i < len(hits); i++ {
		for j := i; j > 0 && hits[j].pos < hits[j-1].pos; j-- {
			hits[j], hits[j-1] = hits[j-1], hits[j]
		}
	}
	var refs []Ref
	index := map[int]int{}
	for _, h := range hits {
		if i, ok := index[h.ref.Number]; ok {
			refs[i].Closing = refs[i].Closing || h.ref.Closing
			continue
		}
		index[h.ref.Number] = len(refs)
		refs = append(refs, h.ref)
	}
	return refs
}

func isRefBlocker(c byte) bool {
	return c == '_' || c == '/' || c == '&' || c == '#' || c == '-' ||
		('0' <= c && c <= '9') || ('a' <= c && c <= 'z') || ('A' <= c && c <= 'Z')
}
