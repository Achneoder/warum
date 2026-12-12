// Package knowledge stores confirmed reasons ("records") as files in the
// repository's .warum directory and finds the code they are anchored to
// (see docs/adr/0004-store-knowledge-as-files-in-the-repository.md and
// docs/adr/0008-record-format-and-anchoring.md).
package knowledge

import (
	"bufio"
	"errors"
	"fmt"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Record is one confirmed reason.
type Record struct {
	ID        string
	Status    string // always "confirmed" for now
	Confirmed time.Time
	Anchors   []Anchor
	Sources   []string
	Body      string
}

// Anchor ties a record to a range of lines.
type Anchor struct {
	Path        string // slash-separated, relative to the repository root
	Start, End  int    // 1-based, inclusive, at the time of anchoring
	Fingerprint string // of the normalised lines
	// Commit is the commit the lines were taken from, when the file had no
	// uncommitted changes. It lets lines be followed through later edits.
	Commit string
}

// StatusConfirmed marks a record a person has agreed to.
const StatusConfirmed = "confirmed"

var (
	idPattern          = regexp.MustCompile(`^[a-z2-7]{8,32}$`)
	fingerprintPattern = regexp.MustCompile(`^[0-9a-f]{16,64}$`)
	shaPattern         = regexp.MustCompile(`^(?:[0-9a-f]{40}|[0-9a-f]{64})$`)
	linesPattern       = regexp.MustCompile(`^(\d{1,9})(?:-(\d{1,9}))?$`)
)

// ValidPath reports whether p is a clean, relative, slash-separated path
// that stays inside the repository's work tree. Records come from
// repositories that may not be trusted, so anchors pointing elsewhere,
// including into .git, are rejected.
func ValidPath(p string) bool {
	if p == "" || p != path.Clean(p) || path.IsAbs(p) || p == "." ||
		strings.HasPrefix(p, "../") || p == ".." ||
		strings.ContainsAny(p, "\\\x00") || len(p) >= 2 && p[1] == ':' {
		return false
	}
	for _, seg := range strings.Split(p, "/") {
		if strings.EqualFold(seg, ".git") {
			return false
		}
	}
	return true
}

// Validate checks a record before it is trusted or written.
func (r *Record) Validate() error {
	if !idPattern.MatchString(r.ID) {
		return fmt.Errorf("invalid id %q", r.ID)
	}
	if r.Status != StatusConfirmed {
		return fmt.Errorf("record %s: unknown status %q", r.ID, r.Status)
	}
	if len(r.Anchors) == 0 {
		return fmt.Errorf("record %s: no anchors", r.ID)
	}
	for _, a := range r.Anchors {
		if !ValidPath(a.Path) {
			return fmt.Errorf("record %s: anchor path %q leaves the repository", r.ID, a.Path)
		}
		if a.Start < 1 || a.End < a.Start || a.End-a.Start >= MaxAnchorLines {
			return fmt.Errorf("record %s: invalid lines %d-%d", r.ID, a.Start, a.End)
		}
		if !fingerprintPattern.MatchString(a.Fingerprint) {
			return fmt.Errorf("record %s: invalid fingerprint", r.ID)
		}
		if a.Commit != "" && !shaPattern.MatchString(a.Commit) {
			return fmt.Errorf("record %s: invalid commit %q", r.ID, a.Commit)
		}
	}
	if strings.TrimSpace(r.Body) == "" {
		return fmt.Errorf("record %s: empty reason", r.ID)
	}
	return nil
}

// Format renders a record as Markdown with YAML front matter.
func Format(r *Record) []byte {
	var b strings.Builder
	b.WriteString("---\n")
	fmt.Fprintf(&b, "id: %s\n", r.ID)
	fmt.Fprintf(&b, "status: %s\n", r.Status)
	if !r.Confirmed.IsZero() {
		fmt.Fprintf(&b, "confirmed: %s\n", r.Confirmed.Format(time.DateOnly))
	}
	b.WriteString("anchors:\n")
	for _, a := range r.Anchors {
		fmt.Fprintf(&b, "  - path: %s\n", quote(a.Path))
		if a.Start == a.End {
			fmt.Fprintf(&b, "    lines: %d\n", a.Start)
		} else {
			fmt.Fprintf(&b, "    lines: %d-%d\n", a.Start, a.End)
		}
		fmt.Fprintf(&b, "    fingerprint: %s\n", a.Fingerprint)
		if a.Commit != "" {
			fmt.Fprintf(&b, "    commit: %s\n", a.Commit)
		}
	}
	if len(r.Sources) > 0 {
		b.WriteString("sources:\n")
		for _, s := range r.Sources {
			fmt.Fprintf(&b, "  - %s\n", quote(s))
		}
	}
	b.WriteString("---\n\n")
	b.WriteString(strings.TrimSpace(r.Body))
	b.WriteString("\n")
	return []byte(b.String())
}

// quote returns s as a YAML scalar, double-quoted when a plain scalar could
// be misread.
func quote(s string) string {
	if s == "" || strings.ContainsAny(s, ":#'\"\\\n\t{}[],&*!|>%@`") || strings.TrimSpace(s) != s ||
		strings.HasPrefix(s, "-") || strings.HasPrefix(s, "?") {
		if strings.HasPrefix(s, "https://") && !strings.ContainsAny(s, " #'\"\\\n\t") {
			return s // URLs read fine as plain scalars
		}
		return strconv.Quote(s)
	}
	return s
}

// Parse reads a record written by Format. It accepts the subset of YAML that
// Format writes, plus comments and blank lines, and rejects anything else
// rather than guessing.
func Parse(data []byte) (*Record, error) {
	text := strings.ReplaceAll(string(data), "\r\n", "\n")
	if !strings.HasPrefix(text, "---\n") {
		return nil, errors.New("missing front matter")
	}
	front, body, ok := strings.Cut(text[4:], "\n---\n")
	if !ok {
		if front, ok = strings.CutSuffix(text[4:], "\n---"); !ok {
			return nil, errors.New("unterminated front matter")
		}
	}
	r := &Record{Body: strings.TrimSpace(body)}
	var (
		section string // "", "anchors" or "sources"
		anchor  *Anchor
	)
	sc := bufio.NewScanner(strings.NewReader(front))
	sc.Buffer(make([]byte, 0, 4096), maxRecordSize)
	for n := 1; sc.Scan(); n++ {
		line := sc.Text()
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		indent := len(line) - len(strings.TrimLeft(line, " "))
		switch {
		case indent == 0:
			anchor = nil
			key, val, err := keyValue(trimmed)
			if err != nil {
				return nil, fmt.Errorf("line %d: %w", n, err)
			}
			section = ""
			switch key {
			case "id":
				r.ID = val
			case "status":
				r.Status = val
			case "confirmed":
				t, err := time.Parse(time.DateOnly, val)
				if err != nil {
					return nil, fmt.Errorf("line %d: invalid date %q", n, val)
				}
				r.Confirmed = t
			case "anchors", "sources":
				if val != "" {
					return nil, fmt.Errorf("line %d: %s must be a list", n, key)
				}
				section = key
			}
		case section == "sources" && strings.HasPrefix(trimmed, "- "):
			v, err := scalar(strings.TrimSpace(trimmed[2:]))
			if err != nil {
				return nil, fmt.Errorf("line %d: %w", n, err)
			}
			r.Sources = append(r.Sources, v)
		case section == "anchors" && strings.HasPrefix(trimmed, "- "):
			r.Anchors = append(r.Anchors, Anchor{})
			anchor = &r.Anchors[len(r.Anchors)-1]
			if err := setAnchorField(anchor, strings.TrimSpace(trimmed[2:])); err != nil {
				return nil, fmt.Errorf("line %d: %w", n, err)
			}
		case section == "anchors" && anchor != nil:
			if err := setAnchorField(anchor, trimmed); err != nil {
				return nil, fmt.Errorf("line %d: %w", n, err)
			}
		default:
			return nil, fmt.Errorf("line %d: unexpected %q", n, trimmed)
		}
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	if err := r.Validate(); err != nil {
		return nil, err
	}
	return r, nil
}

func setAnchorField(a *Anchor, kv string) error {
	key, val, err := keyValue(kv)
	if err != nil {
		return err
	}
	switch key {
	case "path":
		a.Path = val
	case "lines":
		m := linesPattern.FindStringSubmatch(val)
		if m == nil {
			return fmt.Errorf("invalid lines %q", val)
		}
		a.Start, _ = strconv.Atoi(m[1])
		a.End = a.Start
		if m[2] != "" {
			a.End, _ = strconv.Atoi(m[2])
		}
	case "fingerprint":
		a.Fingerprint = val
	case "commit":
		a.Commit = val
	}
	return nil
}

func keyValue(s string) (string, string, error) {
	key, rest, ok := strings.Cut(s, ":")
	if !ok || key == "" || strings.ContainsAny(key, " \"'") {
		return "", "", fmt.Errorf("expected key: value, got %q", s)
	}
	val, err := scalar(strings.TrimSpace(rest))
	return key, val, err
}

func scalar(s string) (string, error) {
	if strings.HasPrefix(s, `"`) {
		v, err := strconv.Unquote(s)
		if err != nil {
			return "", fmt.Errorf("invalid quoted value %s", s)
		}
		return v, nil
	}
	if strings.HasPrefix(s, "'") {
		if len(s) < 2 || !strings.HasSuffix(s, "'") {
			return "", fmt.Errorf("invalid quoted value %s", s)
		}
		return strings.ReplaceAll(s[1:len(s)-1], "''", "'"), nil
	}
	if i := strings.Index(s, " #"); i >= 0 {
		s = strings.TrimSpace(s[:i])
	}
	return s, nil
}
