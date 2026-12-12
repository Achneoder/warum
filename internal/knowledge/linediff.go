package knowledge

import "github.com/Achneoder/warum/internal/history"

// maxEdits bounds the edits diffLines looks for between two versions of a
// file. Beyond it, the differing middle is reported as one hunk: coarser,
// but every line in it still counts as changed.
const maxEdits = 1000

// diffLines returns the hunks that turn a into b, in git's convention: a
// hunk that only inserts has OldStart set to the old line it follows, one
// that only deletes has NewStart set to the new line it follows, and both
// are 0 at the top of the file. Lines are compared exactly.
func diffLines(a, b []string) []history.Hunk {
	pre := 0
	for pre < len(a) && pre < len(b) && a[pre] == b[pre] {
		pre++
	}
	suf := 0
	for suf < len(a)-pre && suf < len(b)-pre && a[len(a)-1-suf] == b[len(b)-1-suf] {
		suf++
	}
	midA, midB := a[pre:len(a)-suf], b[pre:len(b)-suf]
	if len(midA) == 0 && len(midB) == 0 {
		return nil
	}
	ops, ok := myers(midA, midB, maxEdits)
	if !ok {
		return []history.Hunk{hunk(pre, pre, midA, midB)}
	}
	var hunks []history.Hunk
	i, j := 0, 0 // positions in midA, midB
	for k := 0; k < len(ops); {
		if ops[k] == opEqual {
			i, j, k = i+1, j+1, k+1
			continue
		}
		si, sj := i, j
		for k < len(ops) && ops[k] != opEqual {
			if ops[k] == opDelete {
				i++
			} else {
				j++
			}
			k++
		}
		hunks = append(hunks, hunk(pre+si, pre+sj, midA[si:i], midB[sj:j]))
	}
	return hunks
}

// hunk builds a hunk replacing removed, which starts after old line
// oldBefore, with added, which starts after new line newBefore.
func hunk(oldBefore, newBefore int, removed, added []string) history.Hunk {
	h := history.Hunk{
		OldStart: oldBefore, OldLines: len(removed),
		NewStart: newBefore, NewLines: len(added),
		Removed: append([]string(nil), removed...),
		Added:   append([]string(nil), added...),
	}
	if h.OldLines > 0 {
		h.OldStart++
	}
	if h.NewLines > 0 {
		h.NewStart++
	}
	return h
}

const (
	opEqual byte = iota
	opDelete
	opInsert
)

// myers returns a shortest edit script from a to b (Myers, "An O(ND)
// difference algorithm"), or ok=false if it needs more than maxD edits.
func myers(a, b []string, maxD int) (ops []byte, ok bool) {
	n, m := len(a), len(b)
	off := maxD + 1
	v := make([]int, 2*maxD+3)
	var trace [][]int
	for d := 0; d <= maxD; d++ {
		trace = append(trace, append([]int(nil), v...))
		for k := -d; k <= d; k += 2 {
			var x int
			if k == -d || (k != d && v[off+k-1] < v[off+k+1]) {
				x = v[off+k+1]
			} else {
				x = v[off+k-1] + 1
			}
			y := x - k
			for x < n && y < m && a[x] == b[y] {
				x, y = x+1, y+1
			}
			v[off+k] = x
			if x >= n && y >= m {
				return backtrack(trace, off, n, m), true
			}
		}
	}
	return nil, false
}

func backtrack(trace [][]int, off, x, y int) []byte {
	var rev []byte
	for d := len(trace) - 1; d >= 0; d-- {
		v := trace[d]
		k := x - y
		var prevK int
		if k == -d || (k != d && v[off+k-1] < v[off+k+1]) {
			prevK = k + 1
		} else {
			prevK = k - 1
		}
		prevX := v[off+prevK]
		prevY := prevX - prevK
		for x > prevX && y > prevY {
			rev = append(rev, opEqual)
			x, y = x-1, y-1
		}
		if d > 0 {
			if x == prevX {
				rev = append(rev, opInsert)
			} else {
				rev = append(rev, opDelete)
			}
		}
		x, y = prevX, prevY
	}
	for i, j := 0, len(rev)-1; i < j; i, j = i+1, j-1 {
		rev[i], rev[j] = rev[j], rev[i]
	}
	return rev
}
