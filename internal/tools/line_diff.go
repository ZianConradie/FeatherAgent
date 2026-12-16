package tools

import (
	"fmt"
	"strings"
)

type lineDiffOp struct {
	kind    byte
	text    string
	oldLine int
	newLine int
}

// diffPageLines computes a deterministic line diff between two page fragments.
// oldStartLine and newStartLine are 1-based absolute file line numbers for the
// first line of each fragment. It returns the unified diff, the affected old
// and new line ranges and whether any content changed. Large inputs fall back
// to a deterministic common-prefix/common-suffix replacement.
func diffPageLines(oldLines, newLines []string, oldStartLine, newStartLine int) (diff string, oldFirst, oldLast, newFirst, newLast int, changed bool) {
	ops := lineDiffOps(oldLines, newLines, oldStartLine, newStartLine)
	firstChanged := -1
	curOld, curNew := oldStartLine, newStartLine
	oldFirst, oldLast = oldStartLine, oldStartLine-1
	newFirst, newLast = newStartLine, newStartLine-1
	for i, op := range ops {
		switch op.kind {
		case ' ':
			curOld++
			curNew++
		case '-':
			if firstChanged < 0 {
				firstChanged = i
			}
			if oldFirst > oldLast {
				oldFirst = op.oldLine
			}
			oldLast = op.oldLine
			if newFirst > newLast {
				newFirst = op.newLine
			}
			newLast = op.newLine - 1
			curOld++
		case '+':
			if firstChanged < 0 {
				firstChanged = i
			}
			if oldFirst > oldLast {
				oldFirst = op.oldLine
			}
			oldLast = op.oldLine - 1
			if newFirst > newLast {
				newFirst = op.newLine
			}
			newLast = op.newLine
			curNew++
		}
	}
	_ = curOld
	_ = curNew
	if firstChanged < 0 {
		oldFirst = clampLine(oldStartLine, len(oldLines), oldStartLine)
		oldLast = oldFirst
		newFirst = clampLine(newStartLine, len(newLines), newStartLine)
		newLast = newFirst
		return "", oldFirst, oldLast, newFirst, newLast, false
	}
	if oldFirst > oldLast {
		oldLast = oldFirst
	}
	if newFirst > newLast {
		newLast = newFirst
	}
	var out strings.Builder
	const context = 3
	type hunk struct{ start, end int }
	var hunks []hunk
	for i := 0; i < len(ops); i++ {
		if ops[i].kind == ' ' {
			continue
		}
		start := i - context
		if start < 0 {
			start = 0
		}
		end := i + context + 1
		if end > len(ops) {
			end = len(ops)
		}
		if len(hunks) > 0 && start <= hunks[len(hunks)-1].end {
			if end > hunks[len(hunks)-1].end {
				hunks[len(hunks)-1].end = end
			}
		} else {
			hunks = append(hunks, hunk{start, end})
		}
	}
	// Track absolute line cursors at every operation index.
	oldBefore := make([]int, len(ops)+1)
	newBefore := make([]int, len(ops)+1)
	oldBefore[0], newBefore[0] = oldStartLine, newStartLine
	for i, op := range ops {
		oldBefore[i+1] = oldBefore[i]
		newBefore[i+1] = newBefore[i]
		switch op.kind {
		case ' ':
			oldBefore[i+1]++
			newBefore[i+1]++
		case '-':
			oldBefore[i+1]++
		case '+':
			newBefore[i+1]++
		}
	}
	for _, h := range hunks {
		oldCount, newCount := 0, 0
		for _, op := range ops[h.start:h.end] {
			switch op.kind {
			case ' ':
				oldCount++
				newCount++
			case '-':
				oldCount++
			case '+':
				newCount++
			}
		}
		fmt.Fprintf(&out, "@@ -%d,%d +%d,%d @@\n", oldBefore[h.start], oldCount, newBefore[h.start], newCount)
		for _, op := range ops[h.start:h.end] {
			out.WriteByte(op.kind)
			out.WriteString(op.text)
			out.WriteByte('\n')
		}
	}
	return out.String(), oldFirst, oldLast, newFirst, newLast, true
}

func clampLine(line, total, fallback int) int {
	if total == 0 {
		return fallback
	}
	if line < 1 {
		return 1
	}
	if line > total {
		return total
	}
	return line
}

func lineDiffOps(oldLines, newLines []string, oldStartLine, newStartLine int) []lineDiffOp {
	n, m := len(oldLines), len(newLines)
	// Prefix/suffix trim keeps the common case (small edits in large pages)
	// linear without an O(n*m) table.
	prefix := 0
	for prefix < n && prefix < m && oldLines[prefix] == newLines[prefix] {
		prefix++
	}
	suffix := 0
	for suffix < n-prefix && suffix < m-prefix && oldLines[n-1-suffix] == newLines[m-1-suffix] {
		suffix++
	}
	var ops []lineDiffOp
	curOld, curNew := oldStartLine, newStartLine
	for i := 0; i < prefix; i++ {
		ops = append(ops, lineDiffOp{kind: ' ', text: oldLines[i], oldLine: curOld, newLine: curNew})
		curOld++
		curNew++
	}
	a := oldLines[prefix : n-suffix]
	b := newLines[prefix : m-suffix]
	if int64(len(a))*int64(len(b)) <= 4_000_000 {
		ops = append(ops, lcsDiffOps(a, b, curOld, curNew)...)
		curOld += len(a)
		curNew += len(b)
	} else {
		for _, line := range a {
			ops = append(ops, lineDiffOp{kind: '-', text: line, oldLine: curOld, newLine: curNew})
			curOld++
		}
		for _, line := range b {
			ops = append(ops, lineDiffOp{kind: '+', text: line, oldLine: curOld, newLine: curNew})
			curNew++
		}
	}
	for i := n - suffix; i < n; i++ {
		ops = append(ops, lineDiffOp{kind: ' ', text: oldLines[i], oldLine: curOld, newLine: curNew})
		curOld++
		curNew++
	}
	return ops
}

func lcsDiffOps(a, b []string, oldStartLine, newStartLine int) []lineDiffOp {
	n, m := len(a), len(b)
	if n == 0 {
		out := make([]lineDiffOp, 0, m)
		for j, line := range b {
			out = append(out, lineDiffOp{kind: '+', text: line, oldLine: oldStartLine, newLine: newStartLine + j})
		}
		return out
	}
	if m == 0 {
		out := make([]lineDiffOp, 0, n)
		for i, line := range a {
			out = append(out, lineDiffOp{kind: '-', text: line, oldLine: oldStartLine + i, newLine: newStartLine})
		}
		return out
	}
	// Trim common prefix/suffix again inside the LCS window.
	prefix := 0
	for prefix < n && prefix < m && a[prefix] == b[prefix] {
		prefix++
	}
	suffix := 0
	for suffix < n-prefix && suffix < m-prefix && a[n-1-suffix] == b[m-1-suffix] {
		suffix++
	}
	var out []lineDiffOp
	curOld, curNew := oldStartLine, newStartLine
	for i := 0; i < prefix; i++ {
		out = append(out, lineDiffOp{kind: ' ', text: a[i], oldLine: curOld, newLine: curNew})
		curOld++
		curNew++
	}
	aa := a[prefix : n-suffix]
	bb := b[prefix : m-suffix]
	an, bn := len(aa), len(bb)
	dp := make([][]int, an+1)
	for i := range dp {
		dp[i] = make([]int, bn+1)
	}
	for i := an - 1; i >= 0; i-- {
		for j := bn - 1; j >= 0; j-- {
			if aa[i] == bb[j] {
				dp[i][j] = dp[i+1][j+1] + 1
			} else if dp[i+1][j] >= dp[i][j+1] {
				dp[i][j] = dp[i+1][j]
			} else {
				dp[i][j] = dp[i][j+1]
			}
		}
	}
	i, j := 0, 0
	for i < an && j < bn {
		if aa[i] == bb[j] {
			out = append(out, lineDiffOp{kind: ' ', text: aa[i], oldLine: curOld, newLine: curNew})
			i++
			j++
			curOld++
			curNew++
		} else if dp[i+1][j] >= dp[i][j+1] {
			out = append(out, lineDiffOp{kind: '-', text: aa[i], oldLine: curOld, newLine: curNew})
			i++
			curOld++
		} else {
			out = append(out, lineDiffOp{kind: '+', text: bb[j], oldLine: curOld, newLine: curNew})
			j++
			curNew++
		}
	}
	for ; i < an; i++ {
		out = append(out, lineDiffOp{kind: '-', text: aa[i], oldLine: curOld, newLine: curNew})
		curOld++
	}
	for ; j < bn; j++ {
		out = append(out, lineDiffOp{kind: '+', text: bb[j], oldLine: curOld, newLine: curNew})
		curNew++
	}
	for i := n - suffix; i < n; i++ {
		out = append(out, lineDiffOp{kind: ' ', text: a[i], oldLine: curOld, newLine: curNew})
		curOld++
		curNew++
	}
	return out
}
