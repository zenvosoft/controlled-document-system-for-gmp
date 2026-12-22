package domain

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"zenvosoft.com/controlled-document-system-for-gmp/internal/platform/audit"
	"zenvosoft.com/controlled-document-system-for-gmp/internal/platform/fault"
	"zenvosoft.com/controlled-document-system-for-gmp/internal/platform/store"
)

func now() time.Time { return time.Now().UTC() }

// number gives the next free number of a type.
func (s *Service) number(tx *store.Tx, id int64) (Type, string, error) {
	t, err := s.types.Get(tx, id)
	if err != nil || !t.Active {
		return t, "", fault.Invalid("type_id", "Choose a document type from the list.")
	}
	for {
		n := fmt.Sprintf("%s-%03d", t.Prefix, t.Next)
		t.Next++
		if _, taken := s.documents.First(tx, func(d Document) bool { return same(d.Number, n) }); !taken {
			return t, n, s.types.Update(tx, &t)
		}
	}
}

// NewDocument starts a document with version 1 as a draft.
func (s *Service) NewDocument(actor string, typeID int64, department string, v Version) (int64, error) {
	err := s.db.Update(func(tx *store.Tx) error {
		t, number, err := s.number(tx, typeID)
		if err != nil {
			return err
		}
		d := Document{Number: number, TypeID: t.ID, Department: department, Owner: actor, ReviewMonths: t.ReviewMonths}
		if err := s.documents.Insert(tx, &d); err != nil {
			return err
		}
		v.DocumentID, v.Number, v.State, v.Author, v.Reading = d.ID, 1, StateDraft, actor, true
		if err := s.versions.Insert(tx, &v); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "created", "document", d.ID, d.Number+" "+v.Title)
	})
	return v.ID, err
}

// Existing describes a document that was approved before this system.
type Existing struct {
	TypeID     int64
	Number     string
	Department string
	Owner      string
	Version    Version
	Reviewed   Day
}

// TakeOver enters a document that was approved on paper, with its number,
// version and first day.
func (s *Service) TakeOver(actor string, x Existing, up *Upload) (int64, error) {
	if x.Version.Effective > Today() {
		return 0, fault.Invalid("effective", "A document that is not in force yet has to be approved here.")
	}
	if x.Reviewed != "" && (x.Reviewed < x.Version.Effective || x.Reviewed > Today()) {
		return 0, fault.Invalid("reviewed", "The last review must be between the first day and today.")
	}
	people, err := s.People()
	if err != nil {
		return 0, err
	}
	if u, ok := people[x.Owner]; !ok || !author(u) {
		return 0, fault.Invalid("owner", "Choose an author as owner.")
	}
	v := x.Version
	if err := s.attach(&v, up); err != nil {
		return 0, err
	}
	if strings.TrimSpace(v.Body) == "" && v.FileSum == "" {
		return 0, fault.Invalid("body", "Enter the text or attach the file.")
	}
	x.Number = strings.ToUpper(x.Number)
	err = s.db.Update(func(tx *store.Tx) error {
		t, err := s.types.Get(tx, x.TypeID)
		if err != nil || !t.Active {
			return fault.Invalid("type_id", "Choose a document type from the list.")
		}
		if !strings.HasPrefix(x.Number, t.Prefix+"-") {
			return fault.Invalid("number", "The number must start with %s-.", t.Prefix)
		}
		if _, dup := s.documents.First(tx, func(d Document) bool { return same(d.Number, x.Number) }); dup {
			return fault.Invalid("number", "%s already exists.", x.Number)
		}
		d := Document{Number: x.Number, TypeID: t.ID, Department: x.Department, Owner: x.Owner, ReviewMonths: t.ReviewMonths, Reviewed: x.Reviewed}
		if err := s.documents.Insert(tx, &d); err != nil {
			return err
		}
		v.DocumentID, v.State, v.Author, v.Approved = d.ID, StateApproved, x.Owner, now()
		v.ContentSum = contentSum(d, v)
		if err := s.versions.Insert(tx, &v); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "took over", "document", d.ID, fmt.Sprintf("%s %s in force from %s, approved on paper: %s", d.Number, v.Ref(), v.Effective, v.Takeover))
	})
	return v.ID, err
}

// attach stores an upload and notes it on the version.
func (s *Service) attach(v *Version, up *Upload) error {
	if up == nil {
		return nil
	}
	sum, err := s.keep(*up)
	if err != nil {
		return err
	}
	v.FileSum, v.FileName, v.FileSize = sum, cleanName(up.Name), int64(len(up.Data))
	return nil
}

// Revise opens a new draft with the content of the last approved version.
func (s *Service) Revise(actor string, document int64, reason string) (int64, error) {
	var v Version
	err := s.db.Update(func(tx *store.Tx) error {
		f, err := s.file(tx, document)
		if err != nil {
			return err
		}
		if f.Doc.Withdrawn != "" {
			return fault.Invalid("", "%s is withdrawn.", f.Doc.Number)
		}
		if o := f.open(); o.ID != 0 {
			return fault.Invalid("", "Version %d is still open. Finish that one first.", o.Number)
		}
		last := 0
		for _, x := range f.Versions {
			last = x.Number
			if x.State == StateApproved {
				v = x
			}
		}
		v = Version{DocumentID: document, Number: last + 1, Title: v.Title, Reason: reason, Body: v.Body, FileName: v.FileName, FileSum: v.FileSum,
			FileSize: v.FileSize, Reading: true, Author: actor, State: StateDraft}
		if v.Title == "" { // version 1 was given up
			v.Title = f.Versions[len(f.Versions)-1].Title
		}
		if err := s.versions.Insert(tx, &v); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "started "+v.Ref(), "document", document, reason)
	})
	return v.ID, err
}

// Edit is the new content of a draft.
type Edit struct {
	ID         int64
	Seen       int64 // record version the editor started from
	Title      string
	Reason     string
	Changes    string
	Body       string
	Reading    bool
	DropFile   bool
	Attachment *Upload
}

// SaveDraft changes the content of a draft.
func (s *Service) SaveDraft(actor string, e Edit) error {
	var up Version
	if err := s.attach(&up, e.Attachment); err != nil {
		return err
	}
	return s.db.Update(func(tx *store.Tx) error {
		v, err := s.draft(tx, e.ID)
		if err != nil {
			return err
		}
		if int64(v.Version) != e.Seen {
			return fault.Invalid("", "Somebody else saved this draft while you were writing. Copy your text, open the draft again and add it.")
		}
		if v.Number > 1 && e.Changes == "" {
			return fault.Invalid("changes", "Tell the readers what changed.")
		}
		if v.Number == 1 && !e.Reading {
			return fault.Invalid("reading", "The first version always has to be read.")
		}
		v.Title, v.Reason, v.Changes, v.Body, v.Reading = e.Title, e.Reason, e.Changes, plainLines(e.Body), e.Reading
		if e.DropFile {
			v.FileName, v.FileSum, v.FileSize = "", "", 0
		}
		if up.FileSum != "" {
			v.FileName, v.FileSum, v.FileSize = up.FileName, up.FileSum, up.FileSize
		}
		if actor != v.Author && !slices.Contains(v.Editors, actor) {
			v.Editors = append(slices.Clone(v.Editors), actor)
		}
		if err := s.versions.Update(tx, &v); err != nil {
			return err
		}
		detail := v.Ref()
		if v.FileName != "" {
			detail += ", file " + v.FileName
		}
		return s.log.Add(tx, actor, "edited", "document", v.DocumentID, detail)
	})
}

func (s *Service) draft(tx *store.Tx, id int64) (Version, error) {
	v, err := s.versions.Get(tx, id)
	if err == nil && v.State != StateDraft {
		err = fault.Invalid("", "Version %d is not a draft and cannot be changed.", v.Number)
	}
	return v, err
}

// Drop gives up a draft. It stays in the history.
func (s *Service) Drop(actor string, id int64, reason string) error {
	return s.db.Update(func(tx *store.Tx) error {
		v, err := s.draft(tx, id)
		if err != nil {
			return err
		}
		v.State = StateDropped
		if err := s.versions.Update(tx, &v); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "gave up "+v.Ref(), "document", v.DocumentID, reason)
	})
}

// SaveDocument changes department, owner and review period.
func (s *Service) SaveDocument(actor string, d Document) error {
	people, err := s.People()
	if err != nil {
		return err
	}
	if u, ok := people[d.Owner]; !ok || !author(u) {
		return fault.Invalid("owner", "Choose an author as owner.")
	}
	return s.db.Update(func(tx *store.Tx) error {
		old, err := s.documents.Get(tx, d.ID)
		if err != nil {
			return err
		}
		old.Department, old.Owner, old.ReviewMonths = d.Department, d.Owner, d.ReviewMonths
		if err := s.documents.Update(tx, &old); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "changed", "document", d.ID, fmt.Sprintf("Department %s, owner %s, review every %d months", d.Department, d.Owner, d.ReviewMonths))
	})
}

// Distribute sends a document to a reader group.
func (s *Service) Distribute(actor string, document, group int64) error {
	return s.db.Update(func(tx *store.Tx) error {
		d, err := s.documents.Get(tx, document)
		if err != nil {
			return err
		}
		g, err := s.groups.Get(tx, group)
		if err != nil {
			return fault.Invalid("", "Choose a group from the list.")
		}
		if _, dup := s.distributions.First(tx, func(x Distribution) bool { return x.DocumentID == document && x.GroupID == group }); dup {
			return fault.Invalid("", "%s already goes to %s.", d.Number, g.Name)
		}
		if err := s.distributions.Insert(tx, &Distribution{DocumentID: document, GroupID: group, Since: Today()}); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "added readers", "document", document, g.Name)
	})
}

// StopDistribution takes a group off a document.
func (s *Service) StopDistribution(actor string, id int64) (int64, error) {
	var document int64
	err := s.db.Update(func(tx *store.Tx) error {
		x, err := s.distributions.Get(tx, id)
		if err != nil {
			return err
		}
		document = x.DocumentID
		g, err := s.groups.Get(tx, x.GroupID)
		if err != nil {
			return err
		}
		if err := s.distributions.Delete(tx, id); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "removed readers", "document", document, g.Name)
	})
	return document, err
}

// Refer notes that a document mentions another one.
func (s *Service) Refer(actor string, from int64, number string) error {
	return s.db.Update(func(tx *store.Tx) error {
		if _, err := s.documents.Get(tx, from); err != nil {
			return err
		}
		to, ok := s.documents.First(tx, func(d Document) bool { return same(d.Number, number) })
		if !ok {
			return fault.Invalid("", "There is no document %s.", number)
		}
		if to.ID == from {
			return fault.Invalid("", "A document cannot refer to itself.")
		}
		if to.Withdrawn != "" {
			return fault.Invalid("", "%s is withdrawn.", to.Number)
		}
		if _, dup := s.references.First(tx, func(r Reference) bool { return r.FromID == from && r.ToID == to.ID }); dup {
			return fault.Invalid("", "The reference to %s is already there.", to.Number)
		}
		if err := s.references.Insert(tx, &Reference{FromID: from, ToID: to.ID}); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "added reference", "document", from, to.Number)
	})
}

// Unrefer removes a reference.
func (s *Service) Unrefer(actor string, id int64) (int64, error) {
	var from int64
	err := s.db.Update(func(tx *store.Tx) error {
		r, err := s.references.Get(tx, id)
		if err != nil {
			return err
		}
		from = r.FromID
		to, err := s.documents.Get(tx, r.ToID)
		if err != nil {
			return err
		}
		if err := s.references.Delete(tx, id); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "removed reference", "document", from, to.Number)
	})
	return from, err
}

// Withdraw ends a document from a day on. Other documents in force that
// refer to it are named first; anyway confirms that this was considered.
func (s *Service) Withdraw(actor string, id int64, from Day, reason string, anyway bool) error {
	if from < Today() {
		return fault.Invalid("", "A document cannot be withdrawn in the past.")
	}
	return s.db.Update(func(tx *store.Tx) error {
		f, err := s.file(tx, id)
		if err != nil {
			return err
		}
		if f.Doc.Withdrawn != "" {
			return fault.Invalid("", "%s is already withdrawn from %s.", f.Doc.Number, f.Doc.Withdrawn.Text())
		}
		if f.current(from).ID == 0 {
			return fault.Invalid("", "No version is in force on that day. Give up the draft instead.")
		}
		if o := f.open(); o.ID != 0 {
			return fault.Invalid("", "Version %d is still open. Give it up first.", o.Number)
		}
		var users []string
		for _, r := range s.references.List(tx, func(r Reference) bool { return r.ToID == id }) {
			x, err := s.file(tx, r.FromID)
			if err != nil {
				return err
			}
			if x.current(from).ID != 0 {
				users = append(users, x.Doc.Number)
			}
		}
		if len(users) > 0 && !anyway {
			return fault.Invalid("", "Documents in force still mention this one: %s. Change them first, or tick that this was considered.", strings.Join(users, ", "))
		}
		f.Doc.Withdrawn, f.Doc.WithdrawReason = from, reason
		if err := s.documents.Update(tx, &f.Doc); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "withdrew", "document", id, "From "+string(from)+": "+reason)
	})
}

// ReviewUnchanged records a periodic review that needs no new version.
func (s *Service) ReviewUnchanged(actor string, id int64, note string) error {
	return s.db.Update(func(tx *store.Tx) error {
		f, err := s.file(tx, id)
		if err != nil {
			return err
		}
		today := Today()
		v := f.current(today)
		if v.ID == 0 {
			return fault.Invalid("", "No version of %s is in force.", f.Doc.Number)
		}
		if f.Doc.ReviewMonths == 0 {
			return fault.Invalid("", "%s has no periodic review. Set the months first.", f.Doc.Number)
		}
		if o := f.open(); o.ID != 0 {
			return fault.Invalid("", "Version %d is being written, so the document is not unchanged.", o.Number)
		}
		f.Doc.Reviewed = today
		if err := s.documents.Update(tx, &f.Doc); err != nil {
			return err
		}
		if err := s.reviews.Insert(tx, &PeriodicReview{DocumentID: id, VersionID: v.ID, By: actor, Note: note, Next: f.reviewDue(today)}); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "reviewed without change", "document", id, v.Ref()+": "+note+". Next review by "+string(f.reviewDue(today)))
	})
}

// Link is a document linked by a reference.
type Link struct {
	Reference Reference
	Doc       Document
	Title     string
	State     string
}

// VersionRow is a version with its state today.
type VersionRow struct {
	Version Version
	State   string
}

// GroupRow is a group that receives a document.
type GroupRow struct {
	Distribution Distribution
	Group        Group
	Members      int
}

// DocumentView is everything shown on the page of a document.
type DocumentView struct {
	Doc       Document
	Type      Type
	Current   Version
	Waiting   Version
	Open      Version
	Best      Version
	State     string
	Versions  []VersionRow // newest first
	Groups    []GroupRow
	Readers   []ReadTask // of the version in force
	Coming    []ReadTask // of the version that follows
	Read      int
	ReadNext  int
	Refers    []Link
	UsedBy    []Link
	Copies    []CopyRow
	Reviews   []PeriodicReview
	ReviewDue Day
	History   []audit.Entry
}

// ReviewLate reports whether the periodic review is overdue.
func (v DocumentView) ReviewLate() bool { return v.ReviewDue != "" && v.ReviewDue < Today() }

// Document loads the page of a document.
func (s *Service) Document(u Viewer, id int64) (DocumentView, error) {
	var v DocumentView
	people, err := s.People()
	if err != nil {
		return v, err
	}
	today := Today()
	err = s.db.View(func(tx *store.Tx) error {
		f, err := s.file(tx, id)
		if err != nil {
			return err
		}
		v.Doc, v.Current, v.Waiting, v.Open, v.Best, v.ReviewDue = f.Doc, f.current(today), f.waiting(today), f.open(), f.best(today), f.reviewDue(today)
		v.State = f.state(v.Best, today)
		if !u.Author && v.State != StateInForce && v.State != StateWaiting {
			return fault.Denied("This document is not in force.")
		}
		if v.Type, err = s.types.Get(tx, f.Doc.TypeID); err != nil {
			return err
		}
		for i := len(f.Versions) - 1; i >= 0; i-- {
			x := f.Versions[i]
			if st := f.state(x, today); u.Author || st == StateInForce || st == StateWaiting {
				v.Versions = append(v.Versions, VersionRow{x, st})
			}
		}
		rd := s.readership(tx, people)
		for _, d := range rd.distributions[id] {
			v.Groups = append(v.Groups, GroupRow{d, rd.groups[d.GroupID], len(rd.members[d.GroupID])})
		}
		v.Readers, v.Coming = rd.tasks(f, v.Current), rd.tasks(f, v.Waiting)
		for _, t := range v.Readers {
			if t.Done() {
				v.Read++
			}
		}
		for _, t := range v.Coming {
			if t.Done() {
				v.ReadNext++
			}
		}
		link := func(r Reference, other int64) (Link, error) {
			x, err := s.file(tx, other)
			if err != nil {
				return Link{}, err
			}
			b := x.best(today)
			return Link{r, x.Doc, b.Title, x.state(b, today)}, nil
		}
		for _, r := range s.references.List(tx, func(r Reference) bool { return r.FromID == id || r.ToID == id }) {
			if r.FromID == id {
				l, err := link(r, r.ToID)
				if err != nil {
					return err
				}
				v.Refers = append(v.Refers, l)
			} else {
				l, err := link(r, r.FromID)
				if err != nil {
					return err
				}
				v.UsedBy = append(v.UsedBy, l)
			}
		}
		for _, c := range s.copies.List(tx, func(c Copy) bool { return c.DocumentID == id }) {
			v.Copies = append(v.Copies, copyRow(f, c, today))
		}
		slices.Reverse(v.Copies)
		v.Reviews = s.reviews.List(tx, func(r PeriodicReview) bool { return r.DocumentID == id })
		slices.Reverse(v.Reviews)
		v.History = s.log.For(tx, "document", id)
		return nil
	})
	return v, err
}
