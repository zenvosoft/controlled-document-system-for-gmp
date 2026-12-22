package domain

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"zenvosoft.com/controlled-document-system-for-gmp/internal/platform/auth"
	"zenvosoft.com/controlled-document-system-for-gmp/internal/platform/fault"
	"zenvosoft.com/controlled-document-system-for-gmp/internal/platform/store"
)

func author(u auth.User) bool { return u.Can(auth.Operator) }

// touched reports whether a person worked on the content of a version.
func (v Version) touched(username string) bool {
	return v.Author == username || slices.Contains(v.Editors, username)
}

// checkSigner tells why a person cannot sign, or nil.
func checkSigner(people map[string]auth.User, v Version, kind, username string) error {
	u, ok := people[username]
	switch {
	case !ok:
		return fault.Invalid("", "Choose people from the list.")
	case v.touched(username):
		return fault.Invalid("", "%s worked on this version and cannot sign it.", u.Name)
	case kind == SignReview && !author(u):
		return fault.Invalid("", "%s cannot check content. This needs the role Author or higher.", u.Name)
	case kind == SignQuality && !u.Can(auth.Supervisor):
		return fault.Invalid("", "%s cannot approve for quality. This needs the role Quality.", u.Name)
	}
	return nil
}

// Submit sends a draft to the people who have to sign. The author signs with
// this step.
func (s *Service) Submit(actor string, id int64, reviewers, approvers []string, note string) error {
	people, err := s.People()
	if err != nil {
		return err
	}
	return s.db.Update(func(tx *store.Tx) error {
		v, err := s.draft(tx, id)
		if err != nil {
			return err
		}
		if v.Author != actor {
			return fault.Invalid("", "Only the author %s can submit this version.", v.Author)
		}
		d, err := s.documents.Get(tx, v.DocumentID)
		if err != nil {
			return err
		}
		t, err := s.types.Get(tx, d.TypeID)
		if err != nil {
			return err
		}
		if strings.TrimSpace(v.Body) == "" && v.FileSum == "" {
			return fault.Invalid("", "The version is empty. Enter the text or attach a file.")
		}
		if v.Number > 1 && v.Changes == "" {
			return fault.Invalid("", "Edit the draft and tell the readers what changed.")
		}
		if n := s.comments.Count(tx, func(c Comment) bool { return c.VersionID == id && c.Open() }); n > 0 {
			return fault.Invalid("", "%d comments have no answer yet.", n)
		}
		if len(reviewers) != t.Reviewers || len(approvers) != t.Approvers {
			return fault.Invalid("", "%s needs %d people to check the content and %d for quality.", t.Name, t.Reviewers, t.Approvers)
		}
		v.State, v.Round, v.Submitted, v.ContentSum = StateReview, v.Round+1, now(), contentSum(d, v)
		if err := s.versions.Update(tx, &v); err != nil {
			return err
		}
		if err := s.signatures.Insert(tx, &Signature{VersionID: id, Round: v.Round, Kind: SignAuthor, Username: actor, State: SignSigned, At: v.Submitted, Note: note, Sum: v.ContentSum}); err != nil {
			return err
		}
		seen := map[string]bool{}
		for i, name := range append(slices.Clone(reviewers), approvers...) {
			kind := SignReview
			if i >= len(reviewers) {
				kind = SignQuality
			}
			if err := checkSigner(people, v, kind, name); err != nil {
				return err
			}
			if seen[name] {
				return fault.Invalid("", "%s is named twice. Each signature needs another person.", people[name].Name)
			}
			seen[name] = true
			if err := s.signatures.Insert(tx, &Signature{VersionID: id, Round: v.Round, Kind: kind, Username: name, State: SignPending}); err != nil {
				return err
			}
		}
		return s.log.Add(tx, actor, "submitted "+v.Ref(), "document", v.DocumentID, fmt.Sprintf("Round %d, to %s", v.Round, strings.Join(append(slices.Clone(reviewers), approvers...), ", ")))
	})
}

// round lists the signatures of the current round in order.
func (s *Service) round(tx *store.Tx, v Version) []Signature {
	return s.signatures.List(tx, func(x Signature) bool { return x.VersionID == v.ID && x.Round == v.Round })
}

// myTurn finds the pending signature of a person. Quality signs only after
// everybody has checked the content.
func myTurn(list []Signature, username string) (Signature, bool, error) {
	i := slices.IndexFunc(list, func(x Signature) bool { return x.Username == username && x.Pending() })
	if i < 0 {
		return Signature{}, false, fault.Invalid("", "No signature of yours is waiting on this version.")
	}
	left := 0
	for _, x := range list {
		if x.Pending() {
			left++
		}
		if list[i].Kind == SignQuality && x.Kind == SignReview && x.Pending() {
			return Signature{}, false, fault.Invalid("", "%s has to check the content first.", x.Username)
		}
	}
	return list[i], left == 1, nil
}

func (s *Service) inReview(tx *store.Tx, id int64) (Version, error) {
	v, err := s.versions.Get(tx, id)
	if err == nil && v.State != StateReview {
		err = fault.Invalid("", "Version %d is not waiting for signatures.", v.Number)
	}
	return v, err
}

// Sign adds a signature. With the last one the version is approved, and the
// signer sets the first day in force.
func (s *Service) Sign(actor string, id int64, effective Day, note string) (approved bool, err error) {
	err = s.db.Update(func(tx *store.Tx) error {
		v, err := s.inReview(tx, id)
		if err != nil {
			return err
		}
		f, err := s.file(tx, v.DocumentID)
		if err != nil {
			return err
		}
		if f.Doc.Withdrawn != "" {
			return fault.Invalid("", "%s is withdrawn.", f.Doc.Number)
		}
		sig, last, err := myTurn(s.round(tx, v), actor)
		if err != nil {
			return err
		}
		if v.touched(actor) {
			return fault.Invalid("", "You worked on this version and cannot sign it.")
		}
		if n := s.comments.Count(tx, func(c Comment) bool { return c.VersionID == id && c.Open() }); n > 0 {
			return fault.Invalid("", "%d comments have no answer yet.", n)
		}
		if contentSum(f.Doc, v) != v.ContentSum {
			return fault.Invalid("", "The content differs from what was submitted. Reject the version.")
		}
		if v.FileSum != "" {
			if _, err := s.readFile(v.FileSum); err != nil {
				return err
			}
		}
		sig.State, sig.At, sig.Note, sig.Sum = SignSigned, now(), note, v.ContentSum
		if err := s.signatures.Update(tx, &sig); err != nil {
			return err
		}
		if err := s.log.Add(tx, actor, "signed "+v.Ref(), "document", v.DocumentID, strings.TrimSpace(sig.Meaning()+" "+actor+". "+note)); err != nil {
			return err
		}
		if !last {
			return nil
		}
		if effective < Today() {
			return fault.Invalid("", "Yours is the last signature. Enter the first day in force, today or later.")
		}
		for _, x := range f.Versions {
			if x.State == StateApproved && effective <= x.Effective {
				return fault.Invalid("", "Version %d is in force from %s. The new version must start later.", x.Number, x.Effective.Text())
			}
		}
		approved, v.State, v.Approved, v.Effective = true, StateApproved, now(), effective
		if err := s.versions.Update(tx, &v); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "approved "+v.Ref(), "document", v.DocumentID, "In force from "+string(effective))
	})
	return approved, err
}

// endRound closes the open signatures and returns the version to its author.
func (s *Service) endRound(tx *store.Tx, v Version) error {
	for _, x := range s.round(tx, v) {
		if x.Pending() {
			x.State = SignEnded
			if err := s.signatures.Update(tx, &x); err != nil {
				return err
			}
		}
	}
	v.State, v.ContentSum = StateDraft, ""
	return s.versions.Update(tx, &v)
}

// Reject returns a version to the author. All signatures are needed again.
func (s *Service) Reject(actor string, id int64, reason string) error {
	return s.db.Update(func(tx *store.Tx) error {
		v, err := s.inReview(tx, id)
		if err != nil {
			return err
		}
		sig, _, err := myTurn(s.round(tx, v), actor)
		if err != nil {
			return err
		}
		sig.State, sig.At, sig.Note, sig.Sum = SignRejected, now(), reason, v.ContentSum
		if err := s.signatures.Update(tx, &sig); err != nil {
			return err
		}
		if err := s.endRound(tx, v); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "rejected "+v.Ref(), "document", v.DocumentID, reason)
	})
}

// Recall takes a version back before everybody has signed.
func (s *Service) Recall(actor string, id int64, reason string) error {
	return s.db.Update(func(tx *store.Tx) error {
		v, err := s.inReview(tx, id)
		if err != nil {
			return err
		}
		if v.Author != actor {
			return fault.Invalid("", "Only the author %s can take this version back.", v.Author)
		}
		if err := s.endRound(tx, v); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "took back "+v.Ref(), "document", v.DocumentID, reason)
	})
}

// Replace gives an open signature to another person, for example during an
// absence.
func (s *Service) Replace(actor string, id int64, username, reason string) (int64, error) {
	people, err := s.People()
	if err != nil {
		return 0, err
	}
	var version int64
	err = s.db.Update(func(tx *store.Tx) error {
		sig, err := s.signatures.Get(tx, id)
		if err != nil {
			return err
		}
		version = sig.VersionID
		if !sig.Pending() {
			return fault.Invalid("", "This signature is not open.")
		}
		v, err := s.inReview(tx, version)
		if err != nil {
			return err
		}
		if err := checkSigner(people, v, sig.Kind, username); err != nil {
			return err
		}
		if slices.ContainsFunc(s.round(tx, v), func(x Signature) bool { return x.Username == username }) {
			return fault.Invalid("", "%s already has a signature on this version.", people[username].Name)
		}
		old := sig.Username
		sig.Username = username
		if err := s.signatures.Update(tx, &sig); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "replaced signer", "document", v.DocumentID, fmt.Sprintf("%s: %s instead of %s: %s", v.Ref(), username, old, reason))
	})
	return version, err
}

// HandOver gives an open version to another author, for example when somebody
// leaves. The former author still counts as a writer and cannot sign.
func (s *Service) HandOver(actor string, id int64, username, reason string) error {
	people, err := s.People()
	if err != nil {
		return err
	}
	if u, ok := people[username]; !ok || !author(u) {
		return fault.Invalid("", "Choose an author from the list.")
	}
	return s.db.Update(func(tx *store.Tx) error {
		v, err := s.draft(tx, id)
		if err != nil {
			return err
		}
		if v.Author == username {
			return fault.Invalid("", "%s is the author already.", people[username].Name)
		}
		old := v.Author
		v.Editors = slices.DeleteFunc(append(slices.Clone(v.Editors), old), func(x string) bool { return x == username })
		v.Author = username
		if err := s.versions.Update(tx, &v); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "handed over "+v.Ref(), "document", v.DocumentID, fmt.Sprintf("From %s to %s: %s", old, username, reason))
	})
}

// AddComment adds a remark to a version that is not approved yet.
func (s *Service) AddComment(actor string, id int64, place, text string) error {
	return s.db.Update(func(tx *store.Tx) error {
		v, err := s.versions.Get(tx, id)
		if err != nil {
			return err
		}
		if !v.Open() {
			return fault.Invalid("", "Version %d is finished. Start a new version for changes.", v.Number)
		}
		if err := s.comments.Insert(tx, &Comment{VersionID: id, By: actor, Place: place, Text: text}); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "commented on "+v.Ref(), "document", v.DocumentID, strings.TrimPrefix(place+": "+text, ": "))
	})
}

// AnswerComment closes a comment. The person who made it cannot answer it
// unless they wrote the version.
func (s *Service) AnswerComment(actor string, id int64, answer string) (int64, error) {
	var version int64
	err := s.db.Update(func(tx *store.Tx) error {
		c, err := s.comments.Get(tx, id)
		if err != nil {
			return err
		}
		version = c.VersionID
		if !c.Open() {
			return fault.Invalid("", "This comment is already answered.")
		}
		v, err := s.versions.Get(tx, version)
		if err != nil {
			return err
		}
		if !v.touched(actor) {
			return fault.Invalid("", "The author of the version answers comments.")
		}
		c.Answer, c.AnsweredBy, c.AnsweredAt = answer, actor, now()
		if err := s.comments.Update(tx, &c); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "answered comment", "document", v.DocumentID, answer)
	})
	return version, err
}

// Confirm records that a reader has read a version.
func (s *Service) Confirm(actor string, id int64) error {
	people, err := s.People()
	if err != nil {
		return err
	}
	return s.db.Update(func(tx *store.Tx) error {
		f, v, err := s.visible(tx, Viewer{Username: actor}, id)
		if err != nil {
			return err
		}
		tasks := s.readership(tx, people).tasks(f, v)
		i := slices.IndexFunc(tasks, func(t ReadTask) bool { return t.Username == actor })
		if i < 0 {
			return fault.Invalid("", "You are not on the list of readers of %s.", f.Doc.Number)
		}
		if tasks[i].Done() {
			return fault.Invalid("", "You have already confirmed this version.")
		}
		c := Confirmation{DocumentID: f.Doc.ID, VersionID: id, Username: actor, Statement: s.rules(tx).Statement}
		if err := s.confirmations.Insert(tx, &c); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "confirmed reading", "document", f.Doc.ID, v.Ref())
	})
}

// VersionView is everything shown on the page of a version.
type VersionView struct {
	Doc       Document
	Type      Type
	Version   Version
	State     string
	Blocks    []Block
	Current   Version
	Previous  Version // approved version before this one
	Rounds    []Round // newest first
	Comments  []Comment
	Open      int       // comments without answer
	Turn      Signature // of the viewer
	Last      bool      // the viewer gives the last signature
	Wait      string    // why the viewer cannot sign yet
	Task      ReadTask  // of the viewer
	Mine      bool      // the viewer has to read this version
	Copies    []CopyRow
	Names     map[string]string
	Statement string
	Footer    string
	Site      string
	Password  bool
	Propose   Day // first day proposed to the last signer
}

// Round is one submission with its signatures.
type Round struct {
	Number     int
	Signatures []Signature
}

// Name returns the full name of a user.
func (v VersionView) Name(username string) string {
	if n := v.Names[username]; n != "" {
		return n
	}
	return username
}

// Touched reports whether a user worked on this version.
func (v VersionView) Touched(username string) bool { return v.Version.touched(username) }

// names maps user names to full names, former users included.
func (s *Service) names() (map[string]string, error) {
	list, err := s.users()
	out := make(map[string]string, len(list))
	for _, u := range list {
		out[u.Username] = u.Name
	}
	return out, err
}

// VersionDetail loads the page of a version.
func (s *Service) VersionDetail(u Viewer, id int64) (VersionView, error) {
	var v VersionView
	people, err := s.People()
	if err != nil {
		return v, err
	}
	if v.Names, err = s.names(); err != nil {
		return v, err
	}
	today := Today()
	err = s.db.View(func(tx *store.Tx) error {
		f, x, err := s.visible(tx, u, id)
		if err != nil {
			return err
		}
		v.Doc, v.Version, v.State, v.Blocks, v.Current = f.Doc, x, f.state(x, today), Blocks(x.Body), f.current(today)
		if v.Type, err = s.types.Get(tx, f.Doc.TypeID); err != nil {
			return err
		}
		for _, p := range f.Versions {
			if p.Number < x.Number && p.State == StateApproved {
				v.Previous = p
			}
		}
		for _, sig := range s.signatures.List(tx, func(y Signature) bool { return y.VersionID == id }) {
			if n := len(v.Rounds); n == 0 || v.Rounds[n-1].Number != sig.Round {
				v.Rounds = append(v.Rounds, Round{Number: sig.Round})
			}
			r := &v.Rounds[len(v.Rounds)-1]
			r.Signatures = append(r.Signatures, sig)
		}
		slices.Reverse(v.Rounds)
		v.Comments = s.comments.List(tx, func(c Comment) bool { return c.VersionID == id })
		for _, c := range v.Comments {
			if c.Open() {
				v.Open++
			}
		}
		if x.State == StateReview {
			list := s.round(tx, x)
			var turnErr error
			v.Turn, v.Last, turnErr = myTurn(list, u.Username)
			if turnErr != nil && slices.ContainsFunc(list, func(y Signature) bool { return y.Username == u.Username && y.Pending() }) {
				v.Wait = turnErr.Error()
			}
		}
		if v.State == StateInForce || v.State == StateWaiting {
			for _, t := range s.readership(tx, people).tasks(f, x) {
				if t.Username == u.Username {
					v.Task, v.Mine = t, true
				}
			}
		}
		for _, c := range s.copies.List(tx, func(c Copy) bool { return c.VersionID == id }) {
			v.Copies = append(v.Copies, copyRow(f, c, today))
		}
		rules := s.rules(tx)
		v.Statement, v.Footer, v.Site, v.Password, v.Propose = rules.Statement, rules.Footer, rules.Site, rules.Password, today.Add(v.Type.ReadDays)
		return nil
	})
	return v, err
}

// signedWithin is the time from submission of the last round to approval.
func (v Version) signedWithin() time.Duration {
	if v.Approved.IsZero() || v.Submitted.IsZero() {
		return 0
	}
	return v.Approved.Sub(v.Submitted)
}
