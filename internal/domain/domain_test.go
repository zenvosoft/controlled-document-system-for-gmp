package domain

import (
	"strings"
	"testing"

	"zenvosoft.com/controlled-document-system-for-gmp/internal/platform/store"
)

func version(id int64, number int, state string, effective Day, reading bool) Version {
	return Version{Meta: store.Meta{ID: id}, Number: number, State: state, Effective: effective, Reading: reading}
}

func TestStateFollowsTheCalendar(t *testing.T) {
	f := newFile(Document{ReviewMonths: 12}, []Version{
		version(3, 3, StateDraft, "", true),
		version(1, 1, StateApproved, "2026-01-01", true),
		version(2, 2, StateApproved, "2026-06-01", true),
	})
	for _, c := range []struct {
		day    Day
		states string
		review Day
	}{
		{"2025-12-31", "waiting waiting draft", ""},
		{"2026-01-01", "in-force waiting draft", "2027-01-01"},
		{"2026-05-31", "in-force waiting draft", "2027-01-01"},
		{"2026-06-01", "superseded in-force draft", "2027-06-01"},
	} {
		var got []string
		for _, v := range f.Versions {
			got = append(got, f.state(v, c.day))
		}
		if s := strings.Join(got, " "); s != c.states || f.reviewDue(c.day) != c.review {
			t.Errorf("%s: %s, review %s", c.day, s, f.reviewDue(c.day))
		}
	}
	f.Doc.Reviewed = "2027-05-20"
	if d := f.reviewDue("2027-06-01"); d != "2028-05-20" {
		t.Errorf("review after a review: %s", d)
	}
	f.Doc.Withdrawn = "2026-07-01"
	if f.current("2026-06-30").ID != 2 || f.current("2026-07-01").ID != 0 || f.state(f.Versions[1], "2026-07-01") != StateWithdrawn {
		t.Error("withdrawal does not start on its first day")
	}
}

func TestReadingCarriesOver(t *testing.T) {
	f := newFile(Document{}, []Version{
		version(1, 1, StateApproved, "2026-01-01", true),
		version(2, 2, StateDropped, "", true),
		version(3, 3, StateApproved, "2026-02-01", false),
		version(4, 4, StateApproved, "2026-03-01", false),
		version(5, 5, StateApproved, "2026-04-01", true),
	})
	for _, c := range []struct {
		index int
		want  int
	}{{0, 1}, {2, 2}, {3, 3}, {4, 1}} {
		if got := f.readable(f.Versions[c.index]); len(got) != c.want {
			t.Errorf("version %d: %v", c.index+1, got)
		}
	}
	if !f.asksReading(f.Versions[3]) {
		t.Error("version 4 builds on version 1, which has to be read")
	}
}

func TestCompare(t *testing.T) {
	show := func(c []Change) string {
		var b strings.Builder
		for _, x := range c {
			b.WriteString(map[string]string{"same": "=", "add": "+", "del": "-", "skip": "~"}[x.Kind] + x.Text)
		}
		return b.String()
	}
	for _, c := range []struct{ old, new, want string }{
		{"a\nb\nc", "a\nx\nc", "=a-b+x=c"},
		{"a", "a", "~"},
		{"", "a", "-+a"},
		{"1\n2\n3\n4\n5\n6", "1\n2\n3\n4\n5\n6\n7", "~=5=6+7"},
		{"a\r\nb", "a\nb\nb", "=a=b+b"},
	} {
		got, ok := Compare(c.old, c.new)
		if !ok || show(got) != c.want {
			t.Errorf("%q to %q: %s, want %s", c.old, c.new, show(got), c.want)
		}
	}
	if _, ok := Compare(strings.Repeat("a\n", maxCompare+1), strings.Repeat("b\n", 2)); ok {
		t.Error("a very long text must be refused")
	}
}

func TestBlocks(t *testing.T) {
	got := Blocks("# Purpose\nLine one\nline two\n\n- a\n- b\n! Hot\n1. first\n2. second\n\n3. third\n10 mg is not a list")
	kinds := ""
	for _, b := range got {
		kinds += b.Kind + " "
	}
	if kinds != "h p ul warn ol ol p " || got[1].Text != "Line one\nline two" || len(got[2].Items) != 2 || len(got[4].Items) != 2 {
		t.Errorf("%s %+v", kinds, got)
	}
	if len(Blocks("")) != 0 {
		t.Error("empty text")
	}
}

func TestContentSumCoversEveryPart(t *testing.T) {
	doc := Document{Number: "SOP-001"}
	v := Version{Number: 1, Title: "a", Body: "b"}
	base := contentSum(doc, v)
	moved := v
	moved.Title, moved.Reason = "", "a"
	changed := v
	changed.Body = "B"
	if contentSum(doc, moved) == base || contentSum(doc, changed) == base || contentSum(doc, v) != base {
		t.Error("the checksum misses a change")
	}
}

func TestContentType(t *testing.T) {
	for data, want := range map[string]string{"%PDF-1.7": "application/pdf", "hello": "text/plain; charset=utf-8", "MZ\x90\x00": "", "PK\x03\x04": "application/octet-stream"} {
		if got, _ := contentType([]byte(data)); got != want {
			t.Errorf("%q: %q", data, got)
		}
	}
	if n := cleanName(`C:\docs\a"b;.pdf`); n != "a_b_.pdf" {
		t.Errorf("name %q", n)
	}
}
