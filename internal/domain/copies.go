package domain

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"

	"zenvosoft.com/controlled-document-system-for-gmp/internal/platform/fault"
	"zenvosoft.com/controlled-document-system-for-gmp/internal/platform/store"
)

// CopyRow is a printed copy with its document.
type CopyRow struct {
	Copy    Copy
	Doc     Document
	Version Version
	Recall  bool // still out, but its version is no longer in force
}

// Ref is the copy for people.
func (r CopyRow) Ref() string {
	return fmt.Sprintf("%s v%d, copy %d", r.Doc.Number, r.Version.Number, r.Copy.Number)
}

func copyRow(f file, c Copy, d Day) CopyRow {
	r := CopyRow{Copy: c, Doc: f.Doc}
	for _, v := range f.Versions {
		if v.ID == c.VersionID {
			r.Version = v
		}
	}
	r.Recall = c.State == CopyOut && f.current(d).ID != c.VersionID
	return r
}

// IssueCopy gives a number to a printed copy of the version in force.
func (s *Service) IssueCopy(actor string, version int64, holder, place string) (int64, error) {
	var c Copy
	err := s.db.Update(func(tx *store.Tx) error {
		v, err := s.versions.Get(tx, version)
		if err != nil {
			return err
		}
		f, err := s.file(tx, v.DocumentID)
		if err != nil {
			return err
		}
		if f.current(Today()).ID != version {
			return fault.Invalid("", "Only the version in force can be issued as a controlled copy.")
		}
		c = Copy{DocumentID: v.DocumentID, VersionID: version, Holder: holder, Place: place, IssuedBy: actor, State: CopyOut}
		for _, x := range s.copies.List(tx, func(x Copy) bool { return x.DocumentID == v.DocumentID }) {
			c.Number = max(c.Number, x.Number)
		}
		c.Number++
		if err := s.copies.Insert(tx, &c); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "issued copy", "document", v.DocumentID, fmt.Sprintf("Copy %d of %s to %s, %s", c.Number, v.Ref(), holder, place))
	})
	return c.ID, err
}

// CloseCopy records what happened to a printed copy.
func (s *Service) CloseCopy(actor string, id int64, state, note string) error {
	if state != CopyReturned && state != CopyDestroyed && state != CopyLost {
		return fault.Invalid("", "Choose what happened to the copy.")
	}
	if state == CopyLost && note == "" {
		return fault.Invalid("", "Write what was done about the lost copy.")
	}
	return s.db.Update(func(tx *store.Tx) error {
		c, err := s.copies.Get(tx, id)
		if err != nil {
			return err
		}
		if c.State != CopyOut {
			return fault.Invalid("", "This copy is already %s.", c.State)
		}
		c.State, c.ClosedBy, c.ClosedAt, c.Note = state, actor, now(), note
		if err := s.copies.Update(tx, &c); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "closed copy", "document", c.DocumentID, strings.TrimSuffix(fmt.Sprintf("Copy %d %s: %s", c.Number, state, note), ": "))
	})
}

// Copies lists printed copies: first those to collect, then the newest.
func (s *Service) Copies(search, state string) ([]CopyRow, error) {
	var out []CopyRow
	search = strings.ToLower(search)
	err := s.db.View(func(tx *store.Tx) error {
		files := map[int64]file{}
		for _, f := range s.files(tx) {
			files[f.Doc.ID] = f
		}
		for _, c := range s.copies.List(tx, nil) {
			r := copyRow(files[c.DocumentID], c, Today())
			if (state == "recall" && !r.Recall) || (state != "" && state != "recall" && c.State != state) ||
				!strings.Contains(strings.ToLower(r.Ref()+" "+r.Version.Title+" "+c.Holder+" "+c.Place), search) {
				continue
			}
			out = append(out, r)
		}
		return nil
	})
	slices.SortStableFunc(out, func(a, b CopyRow) int {
		if a.Recall != b.Recall {
			if a.Recall {
				return -1
			}
			return 1
		}
		return cmp.Compare(b.Copy.ID, a.Copy.ID)
	})
	return out, err
}

// CopyVersion returns a copy and the version it was printed from.
func (s *Service) CopyVersion(id int64) (Copy, error) {
	var c Copy
	err := s.db.View(func(tx *store.Tx) error {
		var err error
		c, err = s.copies.Get(tx, id)
		return err
	})
	return c, err
}

// Work is what waits for a person.
type Work struct {
	Read    []ReadTask
	Sign    []WorkVersion
	Answer  []WorkVersion
	Drafts  []WorkVersion
	Reviews []Row
	InForce int
	Total   Counts // for quality
}

// WorkVersion is a version with something to do.
type WorkVersion struct {
	Doc     Document
	Version Version
	Count   int
	Since   time.Time
}

// Counts are the numbers of the whole site.
type Counts struct {
	ReadOpen, ReadLate  int
	InReview, Drafts    int
	ReviewLate, Recall  int
	Waiting, NoReaders  int
	OldestSign          time.Time
	WithoutReaderGroups []Row
}

// Work collects the tasks of a person.
func (s *Service) Work(u Viewer) (Work, error) {
	var w Work
	people, err := s.People()
	if err != nil {
		return w, err
	}
	today := Today()
	err = s.db.View(func(tx *store.Tx) error {
		rd := s.readership(tx, people)
		warn := s.rules(tx).WarnDays
		open := map[int64]int{}
		for _, c := range s.comments.List(tx, Comment.Open) {
			open[c.VersionID]++
		}
		for _, f := range s.files(tx) {
			cur, next, o := f.current(today), f.waiting(today), f.open()
			if cur.ID != 0 {
				w.InForce++
			}
			if next.ID != 0 {
				w.Total.Waiting++
			}
			for _, v := range []Version{cur, next} {
				for _, t := range rd.tasks(f, v) {
					if t.Done() {
						continue
					}
					w.Total.ReadOpen++
					if t.Late() {
						w.Total.ReadLate++
					}
					if t.Username == u.Username {
						w.Read = append(w.Read, t)
					}
				}
			}
			if b := f.best(today); (cur.ID != 0 || next.ID != 0) && len(rd.distributions[f.Doc.ID]) == 0 {
				w.Total.NoReaders++
				w.Total.WithoutReaderGroups = append(w.Total.WithoutReaderGroups, Row{Doc: f.Doc, Version: b})
			}
			if due := f.reviewDue(today); due != "" && o.ID == 0 {
				if due < today {
					w.Total.ReviewLate++
				}
				if f.Doc.Owner == u.Username && due <= today.Add(warn) {
					w.Reviews = append(w.Reviews, Row{Doc: f.Doc, Version: cur, ReviewDue: due})
				}
			}
			switch o.State {
			case StateDraft:
				w.Total.Drafts++
				if o.Author == u.Username {
					w.Drafts = append(w.Drafts, WorkVersion{Doc: f.Doc, Version: o, Since: o.UpdatedAt})
				}
			case StateReview:
				w.Total.InReview++
				if w.Total.OldestSign.IsZero() || o.Submitted.Before(w.Total.OldestSign) {
					w.Total.OldestSign = o.Submitted
				}
				if _, _, err := myTurn(s.round(tx, o), u.Username); err == nil {
					w.Sign = append(w.Sign, WorkVersion{Doc: f.Doc, Version: o, Since: o.Submitted})
				}
			}
			if o.ID != 0 && open[o.ID] > 0 && o.touched(u.Username) {
				w.Answer = append(w.Answer, WorkVersion{Doc: f.Doc, Version: o, Count: open[o.ID]})
			}
			for _, c := range s.copies.List(tx, func(c Copy) bool { return c.DocumentID == f.Doc.ID && c.State == CopyOut }) {
				if copyRow(f, c, today).Recall {
					w.Total.Recall++
				}
			}
		}
		return nil
	})
	slices.SortStableFunc(w.Read, func(a, b ReadTask) int { return strings.Compare(string(a.Due), string(b.Due)) })
	slices.SortStableFunc(w.Sign, func(a, b WorkVersion) int { return a.Since.Compare(b.Since) })
	return w, err
}

// ReviewRows lists documents by the date of their periodic review.
func (s *Service) ReviewRows() ([]Row, error) {
	var out []Row
	today := Today()
	err := s.db.View(func(tx *store.Tx) error {
		for _, f := range s.files(tx) {
			if due := f.reviewDue(today); due != "" {
				out = append(out, Row{Doc: f.Doc, Version: f.current(today), Open: f.open(), ReviewDue: due})
			}
		}
		return nil
	})
	slices.SortStableFunc(out, func(a, b Row) int { return strings.Compare(string(a.ReviewDue), string(b.ReviewDue)) })
	return out, err
}

// ReadRow counts the readings of a person or a document.
type ReadRow struct {
	Label string
	ID    int64
	All   int
	Done  int
	Late  int
}

// Percent is confirmed ÷ required × 100, rounded down.
func (r ReadRow) Percent() int { return r.Done * 100 / max(1, r.All) }

// Report is the analysis of a period.
type Report struct {
	Approved    []WorkVersion // in the period
	SignTime    time.Duration // average from last submission to approval
	WriteTime   time.Duration // average from start of the draft to approval
	Measured    int
	Rounds      int // submissions of the approved versions
	FirstRound  int // approved at the first submission
	Rejections  int
	ByState     map[string]int
	ByPerson    []ReadRow // open readings first
	ByDocument  []ReadRow
	Read        ReadRow
	OnTime      int // confirmations in the period not later than the due day
	Confirmed   int
	CopiesOut   int
	CopiesLost  int
	ReviewsLate int
}

// FirstRate is approved at the first submission ÷ approved here × 100.
func (r Report) FirstRate() float64 {
	if r.Measured == 0 {
		return 0
	}
	return float64(r.FirstRound) / float64(r.Measured) * 100
}

// OnTimeRate is confirmed in time ÷ confirmed × 100.
func (r Report) OnTimeRate() float64 {
	if r.Confirmed == 0 {
		return 0
	}
	return float64(r.OnTime) / float64(r.Confirmed) * 100
}

// Report analyses a period, both days included, and the state of today.
func (s *Service) Report(from, to Day) (Report, error) {
	r := Report{ByState: map[string]int{}}
	people, err := s.People()
	if err != nil {
		return r, err
	}
	today := Today()
	in := func(t time.Time) bool { d := DayOf(t); return d >= from && d <= to }
	err = s.db.View(func(tx *store.Tx) error {
		rd := s.readership(tx, people)
		persons := map[string]*ReadRow{}
		for _, f := range s.files(tx) {
			r.ByState[f.state(f.best(today), today)]++
			if due := f.reviewDue(today); due != "" && due < today {
				r.ReviewsLate++
			}
			doc := ReadRow{Label: f.Doc.Number + " " + f.best(today).Title, ID: f.Doc.ID}
			for _, v := range f.Versions {
				if v.State != StateApproved {
					continue
				}
				if v.Takeover == "" && in(v.Approved) {
					r.Approved = append(r.Approved, WorkVersion{Doc: f.Doc, Version: v, Count: v.Round})
					r.Measured++
					r.SignTime += v.signedWithin()
					r.WriteTime += v.Approved.Sub(v.CreatedAt)
					r.Rounds += v.Round
					if v.Round == 1 {
						r.FirstRound++
					}
				}
				counts := v.ID == f.current(today).ID || v.ID == f.waiting(today).ID
				for _, t := range rd.tasks(f, v) {
					if t.Confirmed.VersionID == v.ID && in(t.Confirmed.CreatedAt) {
						r.Confirmed++
						if DayOf(t.Confirmed.CreatedAt) <= t.Due {
							r.OnTime++
						}
					}
					if !counts {
						continue
					}
					p := persons[t.Username]
					if p == nil {
						p = &ReadRow{Label: t.Name}
						persons[t.Username] = p
					}
					for _, x := range []*ReadRow{&doc, p, &r.Read} {
						x.All++
						if t.Done() {
							x.Done++
						}
						if t.Late() {
							x.Late++
						}
					}
				}
			}
			if doc.All > 0 {
				r.ByDocument = append(r.ByDocument, doc)
			}
		}
		for _, p := range persons {
			r.ByPerson = append(r.ByPerson, *p)
		}
		r.Rejections = s.signatures.Count(tx, func(x Signature) bool { return x.State == SignRejected && in(x.At) })
		r.CopiesOut = s.copies.Count(tx, func(c Copy) bool { return c.State == CopyOut })
		r.CopiesLost = s.copies.Count(tx, func(c Copy) bool { return c.State == CopyLost && in(c.ClosedAt) })
		return nil
	})
	if r.Measured > 0 {
		r.SignTime /= time.Duration(r.Measured)
		r.WriteTime /= time.Duration(r.Measured)
	}
	byOpen := func(a, b ReadRow) int {
		return cmp.Or(cmp.Compare(b.Late, a.Late), cmp.Compare(b.All-b.Done, a.All-a.Done), strings.Compare(a.Label, b.Label))
	}
	slices.SortFunc(r.ByPerson, byOpen)
	slices.SortFunc(r.ByDocument, byOpen)
	slices.SortStableFunc(r.Approved, func(a, b WorkVersion) int { return b.Version.Approved.Compare(a.Version.Approved) })
	return r, err
}

// Lookup finds a document by number and gives the version in force and the
// one that follows.
func (s *Service) Lookup(number string) (Document, Version, Version, error) {
	var f file
	err := s.db.View(func(tx *store.Tx) error {
		d, ok := s.documents.First(tx, func(d Document) bool { return same(d.Number, number) })
		if !ok {
			return store.ErrNotFound
		}
		var err error
		f, err = s.file(tx, d.ID)
		return err
	})
	return f.Doc, f.current(Today()), f.waiting(Today()), err
}

// Readings lists every reader of every version in force or coming.
func (s *Service) Readings(openOnly bool) ([]ReadTask, error) {
	people, err := s.People()
	if err != nil {
		return nil, err
	}
	var out []ReadTask
	err = s.db.View(func(tx *store.Tx) error {
		rd := s.readership(tx, people)
		for _, f := range s.files(tx) {
			for _, v := range []Version{f.current(Today()), f.waiting(Today())} {
				for _, t := range rd.tasks(f, v) {
					if !openOnly || !t.Done() {
						out = append(out, t)
					}
				}
			}
		}
		return nil
	})
	return out, err
}
