package domain

import (
	"strconv"
	"strings"
)

// Block is a piece of a document text for display.
type Block struct {
	Kind  string // "h", "p", "ul", "ol" or "warn"
	Text  string
	Items []string
	Start int // first number of a numbered list
}

// Blocks reads the simple writing rules of the editor: "# " starts a heading,
// "- " a list, "1. " a numbered list, "! " a warning. An empty line ends a
// paragraph.
func Blocks(body string) []Block {
	var out []Block
	join := false // the next plain line continues the last paragraph
	item := func(kind, text string) {
		if n := len(out); n > 0 && out[n-1].Kind == kind && join {
			out[n-1].Items = append(out[n-1].Items, text)
		} else {
			out = append(out, Block{Kind: kind, Items: []string{text}})
		}
		join = true
	}
	for _, line := range strings.Split(plainLines(body), "\n") {
		line = strings.TrimSpace(line)
		digits := strings.TrimLeft(line, "0123456789")
		switch {
		case line == "":
			join = false
		case strings.HasPrefix(line, "# "):
			out, join = append(out, Block{Kind: "h", Text: strings.TrimSpace(line[2:])}), false
		case strings.HasPrefix(line, "! "):
			out, join = append(out, Block{Kind: "warn", Text: strings.TrimSpace(line[2:])}), false
		case strings.HasPrefix(line, "- "):
			item("ul", strings.TrimSpace(line[2:]))
		case digits != line && strings.HasPrefix(digits, ". "):
			item("ol", strings.TrimSpace(digits[2:]))
			if b := &out[len(out)-1]; len(b.Items) == 1 {
				b.Start, _ = strconv.Atoi(line[:len(line)-len(digits)])
			}
		case join && out[len(out)-1].Kind == "p":
			out[len(out)-1].Text += "\n" + line
		default:
			out, join = append(out, Block{Kind: "p", Text: line}), true
		}
	}
	return out
}

func plainLines(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\r", "\n")
}

// Change is one line of a comparison.
type Change struct {
	Kind string // "same", "add", "del" or "skip"
	Text string
}

const maxCompare = 3000 // lines on each side after equal ends are removed

// Compare shows what changed between two texts, line by line, with the
// longest common subsequence. Long equal parts are shortened.
func Compare(old, new string) ([]Change, bool) {
	a, b := strings.Split(strings.TrimRight(plainLines(old), "\n"), "\n"), strings.Split(strings.TrimRight(plainLines(new), "\n"), "\n")
	head := 0
	for head < len(a) && head < len(b) && a[head] == b[head] {
		head++
	}
	tail := 0
	for tail < len(a)-head && tail < len(b)-head && a[len(a)-1-tail] == b[len(b)-1-tail] {
		tail++
	}
	x, y := a[head:len(a)-tail], b[head:len(b)-tail]
	if len(x) > maxCompare || len(y) > maxCompare {
		return nil, false
	}
	// longest[i][j] is the length of the common subsequence of x[i:] and y[j:].
	longest := make([][]int16, len(x)+1)
	for i := range longest {
		longest[i] = make([]int16, len(y)+1)
	}
	for i := len(x) - 1; i >= 0; i-- {
		for j := len(y) - 1; j >= 0; j-- {
			if x[i] == y[j] {
				longest[i][j] = longest[i+1][j+1] + 1
			} else {
				longest[i][j] = max(longest[i+1][j], longest[i][j+1])
			}
		}
	}
	var out []Change
	for _, l := range a[:head] {
		out = append(out, Change{"same", l})
	}
	i, j := 0, 0
	for i < len(x) || j < len(y) {
		switch {
		case i < len(x) && j < len(y) && x[i] == y[j]:
			out = append(out, Change{"same", x[i]})
			i, j = i+1, j+1
		case j == len(y) || (i < len(x) && longest[i+1][j] >= longest[i][j+1]):
			out = append(out, Change{"del", x[i]})
			i++
		default:
			out = append(out, Change{"add", y[j]})
			j++
		}
	}
	for _, l := range a[len(a)-tail:] {
		out = append(out, Change{"same", l})
	}
	return shorten(out), true
}

// shorten keeps two equal lines around every change.
func shorten(in []Change) []Change {
	const around = 2
	keep := make([]bool, len(in))
	for i, c := range in {
		if c.Kind == "same" {
			continue
		}
		for k := max(0, i-around); k <= min(len(in)-1, i+around); k++ {
			keep[k] = true
		}
	}
	var out []Change
	for i, c := range in {
		if keep[i] {
			out = append(out, c)
		} else if n := len(out); n == 0 || out[n-1].Kind != "skip" {
			out = append(out, Change{Kind: "skip"})
		}
	}
	return out
}
