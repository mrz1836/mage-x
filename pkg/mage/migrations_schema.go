package mage

import (
	"fmt"
	"strings"
)

const (
	// schemaDiffContext is how many unchanged lines surround each change.
	schemaDiffContext = 3

	// maxSchemaDiffLines caps the diff printed and put in the step summary.
	maxSchemaDiffLines = 200

	// maxSchemaDiffEdits bounds the edit distance the diff searches for, and
	// with it the diff's time and memory (quadratic in this number). Schemas
	// further apart are shown as the old lines removed and the new ones added.
	maxSchemaDiffEdits = 2000
)

// diffOp is one line of a line diff: ' ' kept, '-' only in the first
// sequence, '+' only in the second.
type diffOp struct {
	kind byte
	text string
}

// normalizeSchemaDump returns the statements of a `pg_dump --schema-only`
// output as lines, without what differs between two dumps of identical
// schemas: comments (including pg_dump's header and per-object labels),
// session SET and set_config lines, the \restrict and \unrestrict lines whose
// key is random, blank lines, and trailing whitespace.
func normalizeSchemaDump(dump string) []string {
	raw := strings.Split(dump, "\n")
	lines := make([]string, 0, len(raw))
	for _, line := range raw {
		line = strings.TrimRight(line, " \t\r")
		switch {
		case line == "",
			strings.HasPrefix(line, "--"),
			strings.HasPrefix(line, "SET "),
			strings.HasPrefix(line, "SELECT pg_catalog.set_config("),
			strings.HasPrefix(line, `\restrict`),
			strings.HasPrefix(line, `\unrestrict`):
			continue
		}
		lines = append(lines, line)
	}
	return lines
}

// unifiedDiff returns a unified diff of a and b with schemaDiffContext lines
// of context, or "" when they are equal. Output beyond maxSchemaDiffLines
// lines is cut and counted.
func unifiedDiff(a, b []string, fromName, toName string) string {
	ops := diffLines(a, b)

	type position struct{ a, b int }
	positions := make([]position, len(ops)+1)
	aLine, bLine := 1, 1
	for i, op := range ops {
		positions[i] = position{aLine, bLine}
		if op.kind != '+' {
			aLine++
		}
		if op.kind != '-' {
			bLine++
		}
	}
	positions[len(ops)] = position{aLine, bLine}

	var lines []string
	for i := 0; i < len(ops); {
		if ops[i].kind == ' ' {
			i++
			continue
		}
		start, end := max(0, i-schemaDiffContext), hunkEnd(ops, i)
		aLen, bLen := 0, 0
		for _, op := range ops[start:end] {
			if op.kind != '+' {
				aLen++
			}
			if op.kind != '-' {
				bLen++
			}
		}
		lines = append(lines, fmt.Sprintf("@@ -%d,%d +%d,%d @@", positions[start].a, aLen, positions[start].b, bLen))
		for _, op := range ops[start:end] {
			lines = append(lines, string(op.kind)+op.text)
		}
		i = end
	}
	if len(lines) == 0 {
		return ""
	}

	lines = append([]string{"--- " + fromName, "+++ " + toName}, lines...)
	if len(lines) > maxSchemaDiffLines {
		omitted := len(lines) - maxSchemaDiffLines
		lines = append(lines[:maxSchemaDiffLines], fmt.Sprintf("… %d more diff line(s)", omitted))
	}
	return strings.Join(lines, "\n") + "\n"
}

// hunkEnd returns the end of the hunk that starts with the change at ops[i]:
// it takes in later changes separated by at most twice the context, then
// adds the trailing context.
func hunkEnd(ops []diffOp, i int) int {
	end := i
	for end < len(ops) {
		if ops[end].kind != ' ' {
			end++
			continue
		}
		run := 0
		for end+run < len(ops) && ops[end+run].kind == ' ' {
			run++
		}
		if end+run == len(ops) || run > 2*schemaDiffContext {
			return end + min(run, schemaDiffContext)
		}
		end += run
	}
	return end
}

// diffLines returns the line edits that turn a into b, keeping their common
// prefix and suffix as unchanged lines.
func diffLines(a, b []string) []diffOp {
	prefix := 0
	for prefix < len(a) && prefix < len(b) && a[prefix] == b[prefix] {
		prefix++
	}
	suffix := 0
	for suffix < len(a)-prefix && suffix < len(b)-prefix && a[len(a)-1-suffix] == b[len(b)-1-suffix] {
		suffix++
	}

	ops := make([]diffOp, 0, len(a)+len(b))
	for _, line := range a[:prefix] {
		ops = append(ops, diffOp{kind: ' ', text: line})
	}
	ops = append(ops, diffMiddle(a[prefix:len(a)-suffix], b[prefix:len(b)-suffix])...)
	for _, line := range a[len(a)-suffix:] {
		ops = append(ops, diffOp{kind: ' ', text: line})
	}
	return ops
}

// diffMiddle diffs two sequences with Myers' O(ND) algorithm, where D is the
// number of removed plus added lines, so schemas that differ in a few places
// produce a few small hunks however long they are. When D would exceed
// maxSchemaDiffEdits (two unrelated schemas), it gives up and reports every
// line of a as removed and every line of b as added.
func diffMiddle(a, b []string) []diffOp {
	if trace, ok := myersTrace(a, b); ok {
		return myersOps(a, b, trace)
	}
	ops := make([]diffOp, 0, len(a)+len(b))
	for _, line := range a {
		ops = append(ops, diffOp{kind: '-', text: line})
	}
	for _, line := range b {
		ops = append(ops, diffOp{kind: '+', text: line})
	}
	return ops
}

// myersTrace runs the forward pass of Myers' algorithm. trace[d][k+d] is the
// furthest x reached on diagonal k (x - y = k) with d edits, for k in [-d, d].
// It reports false when more than maxSchemaDiffEdits edits are needed.
func myersTrace(a, b []string) ([][]int, bool) {
	n, m := len(a), len(b)
	limit := min(n+m, maxSchemaDiffEdits)
	offset := limit + 1
	v := make([]int, 2*offset+1)
	var trace [][]int
	for d := 0; d <= limit; d++ {
		for k := -d; k <= d; k += 2 {
			var x int
			if k == -d || (k != d && v[offset+k-1] < v[offset+k+1]) {
				x = v[offset+k+1] // a step down: b[y] is added
			} else {
				x = v[offset+k-1] + 1 // a step right: a[x] is removed
			}
			y := x - k
			for x < n && y < m && a[x] == b[y] {
				x, y = x+1, y+1
			}
			v[offset+k] = x
		}
		trace = append(trace, append([]int(nil), v[offset-d:offset+d+1]...))
		for k := -d; k <= d; k += 2 {
			if v[offset+k] >= n && v[offset+k]-k >= m {
				return trace, true
			}
		}
	}
	return nil, false
}

// myersOps walks the trace back from (len(a), len(b)) to (0, 0) and returns
// the edits in order.
func myersOps(a, b []string, trace [][]int) []diffOp {
	x, y := len(a), len(b)
	reversed := make([]diffOp, 0, len(a)+len(b))
	for d := len(trace) - 1; d > 0; d-- {
		previous := trace[d-1]
		at := func(k int) int { return previous[k+d-1] }
		k := x - y
		down := k == -d || (k != d && at(k-1) < at(k+1))
		prevK := k - 1
		if down {
			prevK = k + 1
		}
		prevX := at(prevK)
		prevY := prevX - prevK

		// The snake of step d starts right after its single edit.
		startX := prevX
		if !down {
			startX++
		}
		for x > startX {
			x, y = x-1, y-1
			reversed = append(reversed, diffOp{kind: ' ', text: a[x]})
		}
		if down {
			reversed = append(reversed, diffOp{kind: '+', text: b[prevY]})
		} else {
			reversed = append(reversed, diffOp{kind: '-', text: a[prevX]})
		}
		x, y = prevX, prevY
	}
	for x > 0 {
		x--
		reversed = append(reversed, diffOp{kind: ' ', text: a[x]})
	}

	ops := make([]diffOp, len(reversed))
	for i, op := range reversed {
		ops[len(reversed)-1-i] = op
	}
	return ops
}

// fenceRepoText prepares text that contains repository or tool output, such
// as migration paths, squawk messages, or a schema diff, for printing. In
// GitHub Actions it is wrapped in ::stop-commands::<token> ... ::<token>:: so
// a crafted line cannot run a workflow command; the token is random and
// absent from the text. Elsewhere text is returned unchanged.
func fenceRepoText(o actionsOutput, text string) (string, error) {
	if !strings.HasSuffix(text, "\n") {
		text += "\n"
	}
	if !o.inGitHubActions() {
		return text, nil
	}
	token, err := o.heredocDelimiter(text)
	if err != nil {
		return "", err
	}
	return "::stop-commands::" + token + "\n" + text + "::" + token + "::\n", nil
}

// markdownCodeBlock returns text in a fenced code block of the given
// language, with a fence longer than any backtick run in text.
func markdownCodeBlock(language, text string) string {
	longest, run := 0, 0
	for _, r := range text {
		if r == '`' {
			run++
			longest = max(longest, run)
			continue
		}
		run = 0
	}
	fence := strings.Repeat("`", max(3, longest+1))
	if !strings.HasSuffix(text, "\n") {
		text += "\n"
	}
	return fence + language + "\n" + text + fence + "\n"
}
