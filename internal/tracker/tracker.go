// Package tracker recognises references to items in issue trackers outside
// the code host (Jira, ClickUp, Linear, ...) and links them, by patterns a
// team configures. Items are only linked, never fetched: a tracker needs
// credentials of its own, and a link is enough to follow the reason
// (ADR 0019).
package tracker

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strings"
)

// File is where a team keeps its links, next to the records.
const File = ".warum/links"

const (
	// MaxLinks bounds the links in use, all sources together.
	MaxLinks      = 20
	maxPatternLen = 200
	maxIDLen      = 64
	maxItems      = 10
	// maxScan bounds the matches of one link read from one text.
	maxScan     = 1000
	placeholder = "{id}"
)

// Link turns the references one pattern matches into URLs.
type Link struct {
	pattern  *regexp.Regexp
	template string
}

// Item is a reference found in text, with its link if the template gives
// one.
type Item struct {
	ID  string `json:"id"`
	URL string `json:"url"`
}

// validID admits only what a tracker key is made of, so that a match taken
// from untrusted text cannot alter the URL it is put into.
var validID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]*$`)

// Parse reads one link: a regular expression, white space, and an https URL
// in which {id} stands for the reference (its first group if the
// expression has one, else all of it).
//
//	CU-([0-9a-z]+)        https://app.clickup.com/t/{id}
//	\b(?:SHOP|PAY)-\d+\b  https://acme.atlassian.net/browse/{id}
func Parse(line string) (Link, error) {
	fields := strings.Fields(line)
	if len(fields) != 2 {
		return Link{}, errors.New("want a pattern and a URL, separated by white space")
	}
	expr, tmpl := fields[0], fields[1]
	if len(expr) > maxPatternLen {
		return Link{}, fmt.Errorf("pattern longer than %d characters", maxPatternLen)
	}
	re, err := regexp.Compile(expr)
	if err != nil {
		return Link{}, fmt.Errorf("pattern: %w", err)
	}
	if re.MatchString("") {
		return Link{}, errors.New("pattern matches empty text")
	}
	if re.NumSubexp() > 1 {
		return Link{}, errors.New("pattern has more than one group; make the others non-capturing with (?:...)")
	}
	if strings.Count(tmpl, placeholder) != 1 {
		return Link{}, fmt.Errorf("URL must contain %s once", placeholder)
	}
	// The reference goes into the path, query or fragment, never the host:
	// text in a commit must not choose where a link leads.
	a, errA := url.Parse(strings.Replace(tmpl, placeholder, "a", 1))
	b, errB := url.Parse(strings.Replace(tmpl, placeholder, "b", 1))
	if errA != nil || errB != nil || a.Scheme != "https" || a.Host == "" || a.User != nil || a.Host != b.Host {
		return Link{}, errors.New("URL must be https://host/... with " + placeholder + " after the host")
	}
	return Link{pattern: re, template: tmpl}, nil
}

// Find lists the references in text that the links recognise, in order of
// appearance, each once, at most maxItems. A reference that two links
// recognise is linked by the first.
func Find(text string, links []Link) []Item {
	type hit struct {
		pos  int
		item Item
	}
	byID := map[string]*hit{}
	var hits []*hit
	for _, l := range links {
		// Matches come in order of position, so a link's earliest
		// references are its first; scanning stops once it has enough
		// that no long text can make it collect without bound.
		found := 0
		for _, m := range l.pattern.FindAllStringSubmatchIndex(text, maxScan) {
			id, key, ok := reference(text, m)
			if !ok {
				continue
			}
			if h, seen := byID[id]; seen {
				h.pos = min(h.pos, m[0]) // an earlier link keeps its URL
				continue
			}
			h := &hit{m[0], Item{ID: id, URL: strings.Replace(l.template, placeholder, key, 1)}}
			byID[id] = h
			hits = append(hits, h)
			if found++; found == maxItems {
				break
			}
		}
	}
	sort.SliceStable(hits, func(i, j int) bool { return hits[i].pos < hits[j].pos })
	items := make([]Item, 0, min(len(hits), maxItems))
	for _, h := range hits[:min(len(hits), maxItems)] {
		items = append(items, h.item)
	}
	return items
}

// reference reads the reference of match m and the part of it that goes
// into the URL: its group if the pattern has one, which must then have
// matched. Both must be plain keys.
func reference(text string, m []int) (id, key string, ok bool) {
	id, key = text[m[0]:m[1]], text[m[0]:m[1]]
	if len(m) > 2 {
		if m[2] < 0 {
			return "", "", false
		}
		key = text[m[2]:m[3]]
	}
	return id, key, len(id) <= maxIDLen && validID.MatchString(id) && validID.MatchString(key)
}

// ParseAll reads links from the lines of a file or configuration; blank
// lines and lines starting with # are skipped. Lines that are not links
// are returned as problems, with their line numbers.
func ParseAll(lines []string) ([]Link, []error) {
	var (
		links []Link
		errs  []error
	)
	for i, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if len(links) == MaxLinks {
			errs = append(errs, fmt.Errorf("line %d: more than %d links; the rest are ignored", i+1, MaxLinks))
			break
		}
		l, err := Parse(line)
		if err != nil {
			errs = append(errs, fmt.Errorf("line %d: %w", i+1, err))
			continue
		}
		links = append(links, l)
	}
	return links, errs
}
