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

	// maxSchemaDiffCells bounds the line-matching table of the diff. Larger
	// differences are shown as the old lines removed and the new ones added.
	maxSchemaDiffCells = 4_000_000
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

// diffMiddle diffs two sequences with a longest-common-subsequence table,
// falling back to "remove all, add all" when the table would be too large.
func diffMiddle(a, b []string) []diffOp {
	n, m := len(a), len(b)
	ops := make([]diffOp, 0, n+m)
	if n == 0 || m == 0 || n*m > maxSchemaDiffCells {
		for _, line := range a {
			ops = append(ops, diffOp{kind: '-', text: line})
		}
		for _, line := range b {
			ops = append(ops, diffOp{kind: '+', text: line})
		}
		return ops
	}

	// lcs[i*(m+1)+j] is the length of the longest common subsequence of
	// a[i:] and b[j:].
	lcs := make([]int32, (n+1)*(m+1))
	at := func(i, j int) int { return i*(m+1) + j }
	for i := n - 1; i >= 0; i-- {
		for j := m - 1; j >= 0; j-- {
			if a[i] == b[j] {
				lcs[at(i, j)] = lcs[at(i+1, j+1)] + 1
			} else {
				lcs[at(i, j)] = max(lcs[at(i+1, j)], lcs[at(i, j+1)])
			}
		}
	}

	i, j := 0, 0
	for i < n && j < m {
		switch {
		case a[i] == b[j]:
			ops = append(ops, diffOp{kind: ' ', text: a[i]})
			i++
			j++
		case lcs[at(i+1, j)] >= lcs[at(i, j+1)]:
			ops = append(ops, diffOp{kind: '-', text: a[i]})
			i++
		default:
			ops = append(ops, diffOp{kind: '+', text: b[j]})
			j++
		}
	}
	for ; i < n; i++ {
		ops = append(ops, diffOp{kind: '-', text: a[i]})
	}
	for ; j < m; j++ {
		ops = append(ops, diffOp{kind: '+', text: b[j]})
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
