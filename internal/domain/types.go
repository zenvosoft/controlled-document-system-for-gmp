// Package domain holds controlled documents, their versions, signatures,
// readers and printed copies, and the rules that connect them.
package domain

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"

	"zenvosoft.com/controlled-document-system-for-gmp/internal/platform/store"
)

const dayLayout = "2006-01-02"

// Day is a calendar day at the site, such as "2026-03-09". Days written like
// this sort correctly.
type Day string

// DayOf returns the local calendar day of t. A zero time gives "".
func DayOf(t time.Time) Day {
	if t.IsZero() {
		return ""
	}
	return Day(t.Local().Format(dayLayout))
}

// Today is the current day at the site.
func Today() Day { return DayOf(time.Now()) }

func (d Day) time() time.Time {
	t, _ := time.ParseInLocation(dayLayout, string(d), time.Local)
	return t
}

// Text is the day for people, or a dash.
func (d Day) Text() string {
	if d == "" {
		return "–"
	}
	return d.time().Format("2 Jan 2006")
}

// Add moves the day by n days.
func (d Day) Add(n int) Day {
	if d == "" {
		return ""
	}
	return DayOf(d.time().AddDate(0, 0, n))
}

// AddMonths moves the day by n months and stays inside the month reached:
// 31 January plus one month is the last day of February.
func (d Day) AddMonths(n int) Day {
	if d == "" {
		return ""
	}
	t := d.time()
	first := time.Date(t.Year(), t.Month()+time.Month(n), 1, 0, 0, 0, 0, time.Local)
	last := first.AddDate(0, 1, -1).Day()
	return DayOf(first.AddDate(0, 0, min(t.Day(), last)-1))
}

// DaysUntil counts the days from d to e.
func (d Day) DaysUntil(e Day) int {
	// Rounded, because a day with a clock change has 23 or 25 hours.
	return int(e.time().Sub(d.time()).Round(24*time.Hour) / (24 * time.Hour))
}

// Settings are the rules of the site.
type Settings struct {
	store.Meta
	Site      string `json:"site"`
	Statement string `json:"statement"` // what a reader confirms
	Footer    string `json:"footer"`    // on pages printed without a copy number
	WarnDays  int    `json:"warn_days"`
	Password  bool   `json:"password"` // ask for the password again when signing
}

func defaults() Settings {
	return Settings{
		Statement: "I have read this version, I understand it and I will work by it.",
		Footer:    "Not a controlled copy. Check the version in force before use.",
		WarnDays:  60,
		Password:  true,
	}
}

// Type is a kind of document with its own numbers and rules.
type Type struct {
	store.Meta
	Prefix       string `json:"prefix"` // such as SOP
	Name         string `json:"name"`
	Next         int    `json:"next"`          // next number to give
	Reviewers    int    `json:"reviewers"`     // expert signatures before quality
	Approvers    int    `json:"approvers"`     // quality signatures
	ReviewMonths int    `json:"review_months"` // periodic review; 0 = none
	ReadDays     int    `json:"read_days"`     // days to confirm reading
	Active       bool   `json:"active"`
}

// Label is the prefix and name together.
func (t Type) Label() string { return t.Prefix + " " + t.Name }

// Document is the identity of a controlled document. Title and content belong
// to its versions.
type Document struct {
	store.Meta
	Number         string `json:"number"`
	TypeID         int64  `json:"type_id"`
	Department     string `json:"department"`
	Owner          string `json:"owner"` // username
	ReviewMonths   int    `json:"review_months"`
	Reviewed       Day    `json:"reviewed"`  // last periodic review without a change
	Withdrawn      Day    `json:"withdrawn"` // first day on which it no longer applies
	WithdrawReason string `json:"withdraw_reason"`
}

// Stored states of a version.
const (
	StateDraft    = "draft"
	StateReview   = "review" // waiting for signatures
	StateApproved = "approved"
	StateDropped  = "dropped" // draft given up
)

// States that follow from the date and from later versions.
const (
	StateWaiting    = "waiting" // approved, not yet in force
	StateInForce    = "in-force"
	StateSuperseded = "superseded"
	StateWithdrawn  = "withdrawn"
)

// StateLabel is the wording shown to people.
func StateLabel(s string) string {
	switch s {
	case StateDraft:
		return "Draft"
	case StateReview:
		return "Waiting for signatures"
	case StateDropped:
		return "Given up"
	case StateWaiting:
		return "Approved, not yet in force"
	case StateInForce:
		return "In force"
	case StateSuperseded:
		return "Superseded"
	case StateWithdrawn:
		return "Withdrawn"
	}
	return s
}

// Version is one issue of a document.
type Version struct {
	store.Meta
	DocumentID int64     `json:"document_id"`
	Number     int       `json:"number"`
	Title      string    `json:"title"`
	Reason     string    `json:"reason"`  // why it is written or changed
	Changes    string    `json:"changes"` // what changed, for readers
	Body       string    `json:"body"`
	FileName   string    `json:"file_name"`
	FileSum    string    `json:"file_sum"` // SHA-256, also the name on disk
	FileSize   int64     `json:"file_size"`
	Reading    bool      `json:"reading"` // readers must confirm this version
	Author     string    `json:"author"`
	Editors    []string  `json:"editors"` // everybody who changed the content
	State      string    `json:"state"`
	Round      int       `json:"round"`       // counts submissions
	ContentSum string    `json:"content_sum"` // fixed at submission
	Submitted  time.Time `json:"submitted"`
	Approved   time.Time `json:"approved"`
	Effective  Day       `json:"effective"`
	Takeover   string    `json:"takeover"` // reference of approvals made on paper
}

// Ref is the version for people, such as "version 3".
func (v Version) Ref() string { return fmt.Sprintf("version %d", v.Number) }

// Open reports whether the version is not finished yet.
func (v Version) Open() bool { return v.State == StateDraft || v.State == StateReview }

// Kinds of signature.
const (
	SignAuthor  = "author"
	SignReview  = "review"
	SignQuality = "quality"
)

// Signature states.
const (
	SignPending  = "pending"
	SignSigned   = "signed"
	SignRejected = "rejected"
	SignEnded    = "ended" // round ended before this person signed
)

// Signature is one place to sign on a version.
type Signature struct {
	store.Meta
	VersionID int64     `json:"version_id"`
	Round     int       `json:"round"`
	Kind      string    `json:"kind"`
	Username  string    `json:"username"`
	State     string    `json:"state"`
	At        time.Time `json:"at"`
	Note      string    `json:"note"`
	Sum       string    `json:"sum"` // content that was signed
}

// Meaning tells what the signature stands for.
func (s Signature) Meaning() string {
	switch s.Kind {
	case SignAuthor:
		return "Written by"
	case SignReview:
		return "Content checked by"
	}
	return "Approved for quality by"
}

// Pending reports whether the signature is still missing.
func (s Signature) Pending() bool { return s.State == SignPending }

// Comment is a remark on a version that is being written or checked.
type Comment struct {
	store.Meta
	VersionID  int64     `json:"version_id"`
	By         string    `json:"by"`
	Place      string    `json:"place"`
	Text       string    `json:"text"`
	Answer     string    `json:"answer"`
	AnsweredBy string    `json:"answered_by"`
	AnsweredAt time.Time `json:"answered_at"`
}

// Open reports whether nobody has answered.
func (c Comment) Open() bool { return c.AnsweredBy == "" }

// Group is a list of readers.
type Group struct {
	store.Meta
	Name string `json:"name"`
}

// Member is one reader in a group.
type Member struct {
	store.Meta
	GroupID  int64  `json:"group_id"`
	Username string `json:"username"`
	Since    Day    `json:"since"`
}

// Distribution sends a document to a group.
type Distribution struct {
	store.Meta
	DocumentID int64 `json:"document_id"`
	GroupID    int64 `json:"group_id"`
	Since      Day   `json:"since"`
}

// Reference says that one document mentions another.
type Reference struct {
	store.Meta
	FromID int64 `json:"from_id"`
	ToID   int64 `json:"to_id"`
}

// Confirmation is a signed statement that a version was read.
type Confirmation struct {
	store.Meta
	DocumentID int64  `json:"document_id"`
	VersionID  int64  `json:"version_id"`
	Username   string `json:"username"`
	Statement  string `json:"statement"`
}

// Copy states.
const (
	CopyOut       = "out"
	CopyReturned  = "returned"
	CopyDestroyed = "destroyed"
	CopyLost      = "lost"
)

// Copy is a printed copy with a number and a holder.
type Copy struct {
	store.Meta
	DocumentID int64     `json:"document_id"`
	VersionID  int64     `json:"version_id"`
	Number     int       `json:"number"` // counts within the document
	Holder     string    `json:"holder"`
	Place      string    `json:"place"`
	IssuedBy   string    `json:"issued_by"`
	State      string    `json:"state"`
	ClosedBy   string    `json:"closed_by"`
	ClosedAt   time.Time `json:"closed_at"`
	Note       string    `json:"note"`
}

// PeriodicReview is the result of a review.
type PeriodicReview struct {
	store.Meta
	DocumentID int64  `json:"document_id"`
	VersionID  int64  `json:"version_id"`
	By         string `json:"by"`
	Note       string `json:"note"`
	Next       Day    `json:"next"`
}

func same(a, b string) bool { return strings.EqualFold(strings.TrimSpace(a), strings.TrimSpace(b)) }

// file is a document with its versions, oldest first.
type file struct {
	Doc      Document
	Versions []Version
}

func newFile(doc Document, versions []Version) file {
	slices.SortFunc(versions, func(a, b Version) int { return cmp.Compare(a.Number, b.Number) })
	return file{doc, versions}
}

// withdrawn reports whether the document no longer applies on a day.
func (f file) withdrawn(d Day) bool { return f.Doc.Withdrawn != "" && d >= f.Doc.Withdrawn }

// current is the version in force on a day: the last approved one whose first
// day has come. ID 0 if there is none.
func (f file) current(d Day) (v Version) {
	if f.withdrawn(d) {
		return v
	}
	for _, x := range f.Versions {
		if x.State == StateApproved && x.Effective <= d {
			v = x
		}
	}
	return v
}

// waiting is the approved version that is not yet in force on a day.
func (f file) waiting(d Day) (v Version) {
	if f.withdrawn(d) {
		return v
	}
	for _, x := range f.Versions {
		if x.State == StateApproved && x.Effective > d && v.ID == 0 {
			v = x
		}
	}
	return v
}

// open is the version that is being written or signed.
func (f file) open() (v Version) {
	for _, x := range f.Versions {
		if x.Open() {
			v = x
		}
	}
	return v
}

// state is the state of a version on a day.
func (f file) state(v Version, d Day) string {
	switch {
	case v.State != StateApproved:
		return v.State
	case f.withdrawn(d):
		return StateWithdrawn
	case v.Effective > d:
		return StateWaiting
	case f.current(d).ID == v.ID:
		return StateInForce
	}
	return StateSuperseded
}

// best is the version that stands for the document in lists: in force, else
// waiting, else open, else the last one.
func (f file) best(d Day) Version {
	for _, v := range []Version{f.current(d), f.waiting(d), f.open()} {
		if v.ID != 0 {
			return v
		}
	}
	if n := len(f.Versions); n > 0 {
		return f.Versions[n-1]
	}
	return Version{}
}

// reviewDue is the last day for the periodic review: the later of first day
// in force and last review, plus the months. "" if no review is planned.
func (f file) reviewDue(d Day) Day {
	v := f.current(d)
	if v.ID == 0 || f.Doc.ReviewMonths == 0 {
		return ""
	}
	return max(v.Effective, f.Doc.Reviewed).AddMonths(f.Doc.ReviewMonths)
}

// readable lists the versions whose confirmation counts for v. A version that
// needs no new confirmation is also covered by the ones before it.
func (f file) readable(v Version) []int64 {
	ids := []int64{v.ID}
	for i := len(f.Versions) - 1; i >= 0; i-- {
		x := f.Versions[i]
		if x.State != StateApproved || x.Number >= v.Number {
			continue
		}
		if v.Reading {
			break
		}
		ids = append(ids, x.ID)
		v = x
	}
	return ids
}

// asksReading reports whether v or a version it builds on wants readers.
func (f file) asksReading(v Version) bool {
	ids := f.readable(v)
	return slices.ContainsFunc(f.Versions, func(x Version) bool { return x.Reading && slices.Contains(ids, x.ID) })
}
