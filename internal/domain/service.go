package domain

import (
	"cmp"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"zenvosoft.com/controlled-document-system-for-gmp/internal/platform/audit"
	"zenvosoft.com/controlled-document-system-for-gmp/internal/platform/auth"
	"zenvosoft.com/controlled-document-system-for-gmp/internal/platform/fault"
	"zenvosoft.com/controlled-document-system-for-gmp/internal/platform/store"
)

// Service is the entry point to all document operations.
type Service struct {
	db            *store.DB
	log           *audit.Log
	users         func() ([]auth.User, error)
	dir           string // attached files
	settings      *store.Table[Settings, *Settings]
	types         *store.Table[Type, *Type]
	documents     *store.Table[Document, *Document]
	versions      *store.Table[Version, *Version]
	signatures    *store.Table[Signature, *Signature]
	comments      *store.Table[Comment, *Comment]
	groups        *store.Table[Group, *Group]
	members       *store.Table[Member, *Member]
	distributions *store.Table[Distribution, *Distribution]
	references    *store.Table[Reference, *Reference]
	confirmations *store.Table[Confirmation, *Confirmation]
	copies        *store.Table[Copy, *Copy]
	reviews       *store.Table[PeriodicReview, *PeriodicReview]
}

// New registers the tables and creates the folder for attached files.
func New(db *store.DB, log *audit.Log, users func() ([]auth.User, error), dataDir string) (*Service, error) {
	dir := filepath.Join(dataDir, "files")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("create folder for files: %w", err)
	}
	return &Service{
		db: db, log: log, users: users, dir: dir,
		settings:      store.NewTable[Settings](db, "settings"),
		types:         store.NewTable[Type](db, "types"),
		documents:     store.NewTable[Document](db, "documents"),
		versions:      store.NewTable[Version](db, "versions"),
		signatures:    store.NewTable[Signature](db, "signatures"),
		comments:      store.NewTable[Comment](db, "comments"),
		groups:        store.NewTable[Group](db, "groups"),
		members:       store.NewTable[Member](db, "members"),
		distributions: store.NewTable[Distribution](db, "distributions"),
		references:    store.NewTable[Reference](db, "document_references"),
		confirmations: store.NewTable[Confirmation](db, "confirmations"),
		copies:        store.NewTable[Copy](db, "copies"),
		reviews:       store.NewTable[PeriodicReview](db, "periodic_reviews"),
	}, nil
}

// Viewer is the person asking. Readers see only what is approved.
type Viewer struct {
	Username string
	Author   bool // may see drafts and older versions
	Quality  bool
}

// People maps user names to active accounts. It must not be called inside a
// transaction.
func (s *Service) People() (map[string]auth.User, error) {
	list, err := s.users()
	out := make(map[string]auth.User, len(list))
	for _, u := range list {
		if u.Active {
			out[u.Username] = u
		}
	}
	return out, err
}

func (s *Service) rules(tx *store.Tx) Settings {
	if v, ok := s.settings.First(tx, nil); ok {
		return v
	}
	return defaults()
}

// Settings returns the rules of the site.
func (s *Service) Settings() (Settings, error) {
	var v Settings
	err := s.db.View(func(tx *store.Tx) error {
		v = s.rules(tx)
		return nil
	})
	return v, err
}

// SaveSettings replaces the rules of the site.
func (s *Service) SaveSettings(actor string, v Settings) error {
	return s.db.Update(func(tx *store.Tx) error {
		old, exists := s.settings.First(tx, nil)
		var err error
		if exists {
			v.Meta = old.Meta
			err = s.settings.Update(tx, &v)
		} else {
			err = s.settings.Insert(tx, &v)
		}
		if err != nil {
			return err
		}
		return s.log.Add(tx, actor, "changed", "settings", v.ID, fmt.Sprintf("Password when signing: %t. Statement: %s", v.Password, v.Statement))
	})
}

// SaveType adds a document type when t.ID is zero and changes it otherwise.
func (s *Service) SaveType(actor string, t Type) (int64, error) {
	t.Prefix = strings.ToUpper(t.Prefix)
	err := s.db.Update(func(tx *store.Tx) error {
		if _, dup := s.types.First(tx, func(x Type) bool { return x.ID != t.ID && same(x.Prefix, t.Prefix) }); dup {
			return fault.Invalid("prefix", "The prefix %s is already used.", t.Prefix)
		}
		action := "changed"
		var err error
		if t.ID == 0 {
			action, t.Active = "created", true
			err = s.types.Insert(tx, &t)
		} else {
			old, gerr := s.types.Get(tx, t.ID)
			if gerr != nil {
				return gerr
			}
			if t.Next < old.Next {
				return fault.Invalid("next", "Numbers up to %d are given. A number is never used twice.", old.Next-1)
			}
			if t.Prefix != old.Prefix && s.documents.Count(tx, func(d Document) bool { return d.TypeID == t.ID }) > 0 {
				return fault.Invalid("prefix", "Documents with the prefix %s exist, so it cannot change.", old.Prefix)
			}
			t.Meta = old.Meta
			err = s.types.Update(tx, &t)
		}
		if err != nil {
			return err
		}
		return s.log.Add(tx, actor, action, "type", t.ID, fmt.Sprintf("%s: %d reviewers, %d quality signatures, review every %d months, %d days to read",
			t.Label(), t.Reviewers, t.Approvers, t.ReviewMonths, t.ReadDays))
	})
	return t.ID, err
}

// Types lists document types by prefix.
func (s *Service) Types(activeOnly bool) ([]Type, error) {
	var out []Type
	err := s.db.View(func(tx *store.Tx) error {
		out = s.types.List(tx, func(t Type) bool { return t.Active || !activeOnly })
		return nil
	})
	slices.SortFunc(out, func(a, b Type) int { return strings.Compare(a.Prefix, b.Prefix) })
	return out, err
}

// Type returns one document type.
func (s *Service) Type(id int64) (Type, error) {
	var t Type
	err := s.db.View(func(tx *store.Tx) error {
		var err error
		t, err = s.types.Get(tx, id)
		return err
	})
	return t, err
}

// files loads every document with its versions, ordered by number.
func (s *Service) files(tx *store.Tx) []file {
	by := map[int64][]Version{}
	for _, v := range s.versions.List(tx, nil) {
		by[v.DocumentID] = append(by[v.DocumentID], v)
	}
	var out []file
	for _, d := range s.documents.List(tx, nil) {
		out = append(out, newFile(d, by[d.ID]))
	}
	slices.SortFunc(out, func(a, b file) int { return strings.Compare(a.Doc.Number, b.Doc.Number) })
	return out
}

func (s *Service) file(tx *store.Tx, document int64) (file, error) {
	d, err := s.documents.Get(tx, document)
	if err != nil {
		return file{}, err
	}
	return newFile(d, s.versions.List(tx, func(v Version) bool { return v.DocumentID == document })), nil
}

// visible loads a version if the viewer may see it.
func (s *Service) visible(tx *store.Tx, u Viewer, version int64) (file, Version, error) {
	v, err := s.versions.Get(tx, version)
	if err != nil {
		return file{}, v, err
	}
	f, err := s.file(tx, v.DocumentID)
	if err != nil {
		return f, v, err
	}
	if st := f.state(v, Today()); !u.Author && st != StateInForce && st != StateWaiting {
		return f, v, fault.Denied("Only the version in force and a coming version are shown to readers.")
	}
	return f, v, nil
}

// Row is a document in a list.
type Row struct {
	Doc       Document
	Type      Type
	Version   Version // stands for the document
	State     string
	Open      Version // new version being made
	Waiting   Version
	ReviewDue Day
	Readers   int
	Read      int
}

// StateText is the state in words.
func (r Row) StateText() string { return StateLabel(r.State) }

// ReviewLate reports whether the periodic review is overdue.
func (r Row) ReviewLate() bool { return r.ReviewDue != "" && r.ReviewDue < Today() }

// Filter narrows the list of documents.
type Filter struct {
	Search     string
	Type       int64
	Department string
	State      string
}

// Documents lists the documents a viewer may see. The search looks into title
// and text of the version shown, the coming one and, for authors, the draft.
func (s *Service) Documents(u Viewer, f Filter) ([]Row, error) {
	people, err := s.People()
	if err != nil {
		return nil, err
	}
	var out []Row
	search, today := strings.ToLower(f.Search), Today()
	err = s.db.View(func(tx *store.Tx) error {
		types := map[int64]Type{}
		for _, t := range s.types.List(tx, nil) {
			types[t.ID] = t
		}
		rd := s.readership(tx, people)
		for _, x := range s.files(tx) {
			v := x.best(today)
			r := Row{Doc: x.Doc, Type: types[x.Doc.TypeID], Version: v, State: x.state(v, today), Open: x.open(), Waiting: x.waiting(today), ReviewDue: x.reviewDue(today)}
			if !u.Author {
				if r.State != StateInForce && r.State != StateWaiting {
					continue
				}
				r.Open = Version{}
			}
			text := x.Doc.Number + " " + x.Doc.Owner
			for _, y := range []Version{v, r.Waiting, r.Open} {
				text += " " + y.Title + " " + y.Body
			}
			if (f.Type != 0 && x.Doc.TypeID != f.Type) || (f.Department != "" && x.Doc.Department != f.Department) || (f.State != "" && r.State != f.State) ||
				!strings.Contains(strings.ToLower(text), search) {
				continue
			}
			if r.State == StateInForce {
				for _, k := range rd.tasks(x, v) {
					r.Readers++
					if k.Done() {
						r.Read++
					}
				}
			}
			out = append(out, r)
		}
		return nil
	})
	return out, err
}

// Departments lists the departments in use.
func (s *Service) Departments() ([]string, error) {
	var out []string
	err := s.db.View(func(tx *store.Tx) error {
		for _, d := range s.documents.List(tx, func(d Document) bool { return d.Department != "" }) {
			out = append(out, d.Department)
		}
		return nil
	})
	slices.Sort(out)
	return slices.Compact(out), err
}

// ReadTask is one reader of one version.
type ReadTask struct {
	Doc       Document
	Version   Version
	Username  string
	Name      string
	Groups    []string
	Due       Day
	Confirmed Confirmation
}

// Done reports whether the reader has confirmed.
func (t ReadTask) Done() bool { return t.Confirmed.ID != 0 }

// Late reports whether the confirmation is overdue.
func (t ReadTask) Late() bool { return !t.Done() && t.Due < Today() }

// readership is what is needed to work out who has to read what.
type readership struct {
	people        map[string]auth.User
	days          map[int64]int // days to read, by type
	groups        map[int64]Group
	members       map[int64][]Member
	distributions map[int64][]Distribution
	confirmed     map[int64][]Confirmation // by version
}

func (s *Service) readership(tx *store.Tx, people map[string]auth.User) readership {
	r := readership{people, map[int64]int{}, map[int64]Group{}, map[int64][]Member{}, map[int64][]Distribution{}, map[int64][]Confirmation{}}
	for _, t := range s.types.List(tx, nil) {
		r.days[t.ID] = t.ReadDays
	}
	for _, g := range s.groups.List(tx, nil) {
		r.groups[g.ID] = g
	}
	for _, m := range s.members.List(tx, nil) {
		r.members[m.GroupID] = append(r.members[m.GroupID], m)
	}
	for _, d := range s.distributions.List(tx, nil) {
		r.distributions[d.DocumentID] = append(r.distributions[d.DocumentID], d)
	}
	for _, c := range s.confirmations.List(tx, nil) {
		r.confirmed[c.VersionID] = append(r.confirmed[c.VersionID], c)
	}
	return r
}

// tasks lists the readers of an approved version by name. Everybody has until
// the later of
//   - the first day of the version,
//   - the day they joined the group + days to read,
//   - the day the group was added to the document + days to read.
//
// Whoever is in several groups gets the earliest of these days.
func (r readership) tasks(f file, v Version) []ReadTask {
	if v.ID == 0 || !f.asksReading(v) {
		return nil
	}
	days, by := r.days[f.Doc.TypeID], map[string]*ReadTask{}
	for _, d := range r.distributions[f.Doc.ID] {
		for _, m := range r.members[d.GroupID] {
			u, active := r.people[m.Username]
			if !active {
				continue
			}
			due := v.Effective
			// Whoever was there before the version was approved has the time
			// between approval and first day.
			if since := max(m.Since, d.Since); since >= DayOf(v.Approved) {
				due = max(due, since.Add(days))
			}
			t := by[m.Username]
			if t == nil {
				t = &ReadTask{Doc: f.Doc, Version: v, Username: m.Username, Name: u.Name, Due: due}
				by[m.Username] = t
			}
			t.Due = min(t.Due, due)
			t.Groups = append(t.Groups, r.groups[d.GroupID].Name)
		}
	}
	var out []ReadTask
	valid := f.readable(v)
	for _, t := range by {
		for _, id := range valid {
			for _, c := range r.confirmed[id] {
				if c.Username == t.Username && t.Confirmed.ID == 0 {
					t.Confirmed = c
				}
			}
		}
		slices.Sort(t.Groups)
		out = append(out, *t)
	}
	slices.SortFunc(out, func(a, b ReadTask) int {
		return cmp.Or(strings.Compare(a.Name, b.Name), strings.Compare(a.Username, b.Username))
	})
	return out
}

// SaveGroup adds a reader group or changes its name.
func (s *Service) SaveGroup(actor string, g Group) (int64, error) {
	err := s.db.Update(func(tx *store.Tx) error {
		if _, dup := s.groups.First(tx, func(x Group) bool { return x.ID != g.ID && same(x.Name, g.Name) }); dup {
			return fault.Invalid("name", "The group %s already exists.", g.Name)
		}
		action := "renamed"
		var err error
		if g.ID == 0 {
			action = "created"
			err = s.groups.Insert(tx, &g)
		} else {
			old, gerr := s.groups.Get(tx, g.ID)
			if gerr != nil {
				return gerr
			}
			g.Meta = old.Meta
			err = s.groups.Update(tx, &g)
		}
		if err != nil {
			return err
		}
		return s.log.Add(tx, actor, action, "group", g.ID, g.Name)
	})
	return g.ID, err
}

// AddMember puts a user into a group.
func (s *Service) AddMember(actor string, group int64, username string) error {
	people, err := s.People()
	if err != nil {
		return err
	}
	if _, ok := people[username]; !ok {
		return fault.Invalid("username", "Choose a user from the list.")
	}
	return s.db.Update(func(tx *store.Tx) error {
		if _, err := s.groups.Get(tx, group); err != nil {
			return err
		}
		if _, dup := s.members.First(tx, func(m Member) bool { return m.GroupID == group && m.Username == username }); dup {
			return fault.Invalid("username", "%s is already in this group.", people[username].Name)
		}
		if err := s.members.Insert(tx, &Member{GroupID: group, Username: username, Since: Today()}); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "added member", "group", group, username)
	})
}

// RemoveMember takes a user out of a group. Confirmations are kept.
func (s *Service) RemoveMember(actor string, id int64) (int64, error) {
	var group int64
	err := s.db.Update(func(tx *store.Tx) error {
		m, err := s.members.Get(tx, id)
		if err != nil {
			return err
		}
		group = m.GroupID
		if err := s.members.Delete(tx, id); err != nil {
			return err
		}
		return s.log.Add(tx, actor, "removed member", "group", group, m.Username)
	})
	return group, err
}

// GroupView is a group with its members and documents.
type GroupView struct {
	Group     Group
	Members   []MemberRow
	Documents []Row
	History   []audit.Entry
}

// MemberRow is a member with the open readings from all groups.
type MemberRow struct {
	Member Member
	Name   string
	Active bool
	Open   int
	Late   int
}

// Groups lists groups by name.
func (s *Service) Groups() ([]GroupView, error) {
	var out []GroupView
	err := s.db.View(func(tx *store.Tx) error {
		for _, g := range s.groups.List(tx, nil) {
			v := GroupView{Group: g}
			for _, m := range s.members.List(tx, func(m Member) bool { return m.GroupID == g.ID }) {
				v.Members = append(v.Members, MemberRow{Member: m})
			}
			for range s.distributions.Count(tx, func(d Distribution) bool { return d.GroupID == g.ID }) {
				v.Documents = append(v.Documents, Row{})
			}
			out = append(out, v)
		}
		return nil
	})
	slices.SortFunc(out, func(a, b GroupView) int {
		return strings.Compare(strings.ToLower(a.Group.Name), strings.ToLower(b.Group.Name))
	})
	return out, err
}

// GroupDetail loads the page of a group.
func (s *Service) GroupDetail(id int64) (GroupView, error) {
	var v GroupView
	people, err := s.People()
	if err != nil {
		return v, err
	}
	err = s.db.View(func(tx *store.Tx) error {
		if v.Group, err = s.groups.Get(tx, id); err != nil {
			return err
		}
		rd, today := s.readership(tx, people), Today()
		open, late := map[string]int{}, map[string]int{}
		for _, f := range s.files(tx) {
			for _, x := range []Version{f.current(today), f.waiting(today)} {
				for _, t := range rd.tasks(f, x) {
					if !t.Done() {
						open[t.Username]++
					}
					if t.Late() {
						late[t.Username]++
					}
				}
			}
			if slices.ContainsFunc(rd.distributions[f.Doc.ID], func(d Distribution) bool { return d.GroupID == id }) {
				b := f.best(today)
				v.Documents = append(v.Documents, Row{Doc: f.Doc, Version: b, State: f.state(b, today)})
			}
		}
		for _, m := range rd.members[id] {
			u, active := people[m.Username]
			v.Members = append(v.Members, MemberRow{m, cmp.Or(u.Name, m.Username), active, open[m.Username], late[m.Username]})
		}
		slices.SortFunc(v.Members, func(a, b MemberRow) int { return strings.Compare(a.Name, b.Name) })
		v.History = s.log.For(tx, "group", id)
		return nil
	})
	return v, err
}
