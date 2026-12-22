package handlers

import (
	"fmt"
	"net/url"
	"strconv"

	"zenvosoft.com/controlled-document-system-for-gmp/internal/domain"
	"zenvosoft.com/controlled-document-system-for-gmp/internal/platform/auth"
	"zenvosoft.com/controlled-document-system-for-gmp/internal/platform/fault"
	"zenvosoft.com/controlled-document-system-for-gmp/internal/platform/web"
)

func (h *handler) filter(c *web.Ctx) domain.Filter {
	id, _ := strconv.ParseInt(c.Query("type"), 10, 64)
	return domain.Filter{Search: c.Query("q"), Type: id, Department: c.Query("department"), State: c.Query("state")}
}

func (h *handler) documentList(c *web.Ctx) error {
	f := h.filter(c)
	rows, err := h.svc.Documents(viewer(c), f)
	if err != nil {
		return err
	}
	types, err := h.svc.Types(false)
	if err != nil {
		return err
	}
	departments, err := h.svc.Departments()
	if err != nil {
		return err
	}
	states := []web.Option{}
	for _, s := range []string{domain.StateInForce, domain.StateWaiting, domain.StateDraft, domain.StateReview, domain.StateWithdrawn, domain.StateDropped} {
		states = append(states, web.Option{Value: s, Label: domain.StateLabel(s)})
	}
	rows, p := web.Paginate(c, rows, 50)
	return c.Render("documents", "Documents", struct {
		Rows        []domain.Row
		Pager       web.Pager
		Filter      domain.Filter
		Types       []domain.Type
		Departments []string
		States      []web.Option
		Export      string
	}{rows, p, f, types, departments, states, url.Values{"q": {f.Search}, "type": {c.Query("type")}, "department": {f.Department}, "state": {f.State}}.Encode()})
}

func (h *handler) documentCSV(c *web.Ctx) error {
	rows, err := h.svc.Documents(viewer(c), h.filter(c))
	if err != nil {
		return err
	}
	out := make([][]string, len(rows))
	for i, r := range rows {
		out[i] = []string{r.Doc.Number, r.Version.Title, r.Type.Name, r.Doc.Department, r.Doc.Owner, fmt.Sprint(r.Version.Number), r.StateText(),
			string(r.Version.Effective), string(r.ReviewDue), fmt.Sprint(r.Readers), fmt.Sprint(r.Read)}
	}
	return c.CSV("documents.csv", []string{"number", "title", "type", "department", "owner", "version", "state", "in_force_from", "review_by", "readers", "confirmed"}, out)
}

type documentForm struct {
	F           *web.Form
	Types       []web.Option
	Authors     []web.Option
	Departments []string
	Doc         domain.Document
}

func (h *handler) documentForm(f *web.Form) (documentForm, error) {
	d := documentForm{F: f}
	var err error
	if d.Types, err = h.typeOptions(); err != nil {
		return d, err
	}
	if d.Authors, err = h.people(auth.Operator, nil); err != nil {
		return d, err
	}
	d.Departments, err = h.svc.Departments()
	return d, err
}

// show renders a document form, with status 422 when it has errors.
func (h *handler) show(c *web.Ctx, name, title string, f *web.Form, doc domain.Document) error {
	d, err := h.documentForm(f)
	if err != nil {
		return err
	}
	d.Doc = doc
	if !f.OK() {
		return c.RenderInvalid(name, title, d)
	}
	return c.Render(name, title, d)
}

func (h *handler) documentNew(c *web.Ctx) error {
	return h.show(c, "document_new", "New document", web.NewForm(nil), domain.Document{})
}

func (h *handler) documentCreate(c *web.Ctx) error {
	f := c.Form()
	typeID := f.ID("type_id", "Document type", true)
	department := f.Text("department", "Department", 60, false)
	v := domain.Version{Title: f.Text("title", "Title", 150, true), Reason: f.Text("reason", "Reason", 500, true)}
	if f.OK() {
		id, err := h.svc.NewDocument(c.Actor(), typeID, department, v)
		if err == nil {
			return c.Redirect(versionURL(id)+"/edit", "ok", "Number assigned. Write the text or attach the file.")
		}
		if !f.Absorb(err) {
			return err
		}
	}
	return h.show(c, "document_new", "New document", f, domain.Document{})
}

func (h *handler) takeoverForm(c *web.Ctx) error {
	return h.show(c, "takeover", "Take over an approved document", web.NewForm(map[string]string{"version": "1"}), domain.Document{})
}

func (h *handler) takeoverSave(c *web.Ctx) error {
	f := c.Form()
	x := domain.Existing{TypeID: f.ID("type_id", "Document type", true), Number: f.Text("number", "Number", 30, true), Department: f.Text("department", "Department", 60, false),
		Owner: f.Text("owner", "Owner", 60, true), Reviewed: formDay(f, "reviewed", "Last review", false)}
	x.Version = domain.Version{Number: int(f.Int("version", "Version", 1, 9999, true)), Title: f.Text("title", "Title", 150, true), Body: f.Text("body", "Text", 200_000, false),
		Reason: "Taken over", Effective: formDay(f, "effective", "In force from", true), Takeover: f.Text("takeover", "Approval on paper", 200, true), Reading: f.Bool("reading")}
	if f.OK() {
		id, err := h.svc.TakeOver(c.Actor(), x, upload(c))
		if err == nil {
			return c.Redirect(versionURL(id), "ok", "Document taken over.")
		}
		if !f.Absorb(err) {
			return err
		}
	}
	return h.show(c, "takeover", "Take over an approved document", f, domain.Document{})
}

type documentData struct {
	domain.DocumentView
	F         *web.Form
	AllGroups []web.Option
}

func (h *handler) documentShow(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	d := documentData{F: web.NewForm(map[string]string{"from": string(domain.Today())})}
	if d.DocumentView, err = h.svc.Document(viewer(c), id); err != nil {
		return err
	}
	groups, err := h.svc.Groups()
	if err != nil {
		return err
	}
	for _, g := range groups {
		used := false
		for _, x := range d.Groups {
			used = used || x.Group.ID == g.Group.ID
		}
		if !used {
			d.AllGroups = append(d.AllGroups, web.Option{Value: fmt.Sprint(g.Group.ID), Label: g.Group.Name})
		}
	}
	return c.Render("document", d.Doc.Number+" "+d.Best.Title, d)
}

func (h *handler) documentEdit(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	v, err := h.svc.Document(viewer(c), id)
	if err != nil {
		return err
	}
	return h.show(c, "document_edit", "Edit "+v.Doc.Number, web.NewForm(map[string]string{"department": v.Doc.Department, "owner": v.Doc.Owner, "review_months": fmt.Sprint(v.Doc.ReviewMonths)}), v.Doc)
}

func (h *handler) documentSave(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	f := c.Form()
	d := domain.Document{Department: f.Text("department", "Department", 60, false), Owner: f.Text("owner", "Owner", 60, true), ReviewMonths: int(f.Int("review_months", "Months", 0, 120, true))}
	d.ID = id
	if f.OK() {
		err := h.svc.SaveDocument(c.Actor(), d)
		if err == nil {
			return c.Redirect(documentURL(id), "ok", "Saved.")
		}
		if !f.Absorb(err) {
			return err
		}
	}
	return h.show(c, "document_edit", "Edit document", f, d)
}

func readerRows(list []domain.ReadTask) [][]string {
	out := make([][]string, len(list))
	for i, t := range list {
		at := ""
		if t.Done() {
			at = t.Confirmed.CreatedAt.Local().Format("2006-01-02 15:04")
		}
		out[i] = []string{t.Doc.Number, t.Version.Title, fmt.Sprint(t.Version.Number), t.Username, t.Name, string(t.Due), at, yes(t.Late())}
	}
	return out
}

var readerHead = []string{"number", "title", "version", "user", "name", "read_by", "confirmed_at", "overdue"}

func (h *handler) readerCSV(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	v, err := h.svc.Document(viewer(c), id)
	if err != nil {
		return err
	}
	return c.CSV("readers-"+v.Doc.Number+".csv", readerHead, readerRows(append(v.Readers, v.Coming...)))
}

func (h *handler) readingCSV(c *web.Ctx) error {
	list, err := h.svc.Readings(c.Query("open") != "")
	if err != nil {
		return err
	}
	return c.CSV("readings.csv", readerHead, readerRows(list))
}

// act runs a small form on the page of a document.
func (h *handler) act(c *web.Ctx, done string, do func(id int64, f *web.Form) error) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	if err := do(id, c.Form()); err != nil {
		return err
	}
	return c.Redirect(documentURL(id), "ok", done)
}

func (h *handler) revise(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	f := c.Form()
	reason := f.Text("reason", "Reason", 500, true)
	if !f.OK() {
		return formFault(f)
	}
	v, err := h.svc.Revise(c.Actor(), id, reason)
	if err != nil {
		return err
	}
	return c.Redirect(versionURL(v)+"/edit", "ok", "New draft with the content of the last version.")
}

func (h *handler) withdraw(c *web.Ctx) error {
	return h.act(c, "Withdrawn. Collect the printed copies.", func(id int64, f *web.Form) error {
		from, reason := formDay(f, "from", "First day without the document", true), f.Text("reason", "Reason", 500, true)
		if !f.OK() {
			return formFault(f)
		}
		return h.svc.Withdraw(c.Actor(), id, from, reason, f.Bool("anyway"))
	})
}

func (h *handler) reviewed(c *web.Ctx) error {
	return h.act(c, "Review recorded.", func(id int64, f *web.Form) error {
		note := f.Text("note", "What was checked", 500, true)
		if !f.OK() {
			return formFault(f)
		}
		if err := h.sign(c, f); err != nil {
			return err
		}
		return h.svc.ReviewUnchanged(c.Actor(), id, note)
	})
}

func (h *handler) distribute(c *web.Ctx) error {
	return h.act(c, "Group added.", func(id int64, f *web.Form) error {
		group := f.ID("group_id", "Group", true)
		if !f.OK() {
			return formFault(f)
		}
		return h.svc.Distribute(c.Actor(), id, group)
	})
}

func (h *handler) distributeEnd(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	doc, err := h.svc.StopDistribution(c.Actor(), id)
	if err != nil {
		return err
	}
	return c.Redirect(documentURL(doc), "ok", "Group removed. Confirmations are kept.")
}

func (h *handler) refer(c *web.Ctx) error {
	return h.act(c, "Reference added.", func(id int64, f *web.Form) error {
		number := f.Text("number", "Number", 30, true)
		if !f.OK() {
			return formFault(f)
		}
		return h.svc.Refer(c.Actor(), id, number)
	})
}

func (h *handler) unrefer(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	doc, err := h.svc.Unrefer(c.Actor(), id)
	if err != nil {
		return err
	}
	return c.Redirect(documentURL(doc), "ok", "Reference removed.")
}

func (h *handler) typeList(c *web.Ctx) error {
	list, err := h.svc.Types(false)
	if err != nil {
		return err
	}
	return c.Render("types", "Document types", list)
}

type typeData struct {
	F  *web.Form
	ID int64
}

func (h *handler) typeNew(c *web.Ctx) error {
	return c.Render("type_form", "New document type", typeData{F: web.NewForm(map[string]string{"next": "1", "reviewers": "1", "approvers": "1", "review_months": "24", "read_days": "14"})})
}

func (h *handler) typeEdit(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	t, err := h.svc.Type(id)
	if err != nil {
		return err
	}
	f := web.NewForm(map[string]string{"prefix": t.Prefix, "name": t.Name, "next": fmt.Sprint(t.Next), "reviewers": fmt.Sprint(t.Reviewers), "approvers": fmt.Sprint(t.Approvers),
		"review_months": fmt.Sprint(t.ReviewMonths), "read_days": fmt.Sprint(t.ReadDays)})
	if t.Active {
		f.Values.Set("active", "on")
	}
	return c.Render("type_form", t.Label(), typeData{f, id})
}

func (h *handler) typeSave(c *web.Ctx) error {
	id, err := pathID(c)
	if err != nil {
		return err
	}
	f := c.Form()
	t := domain.Type{Prefix: f.Text("prefix", "Prefix", 10, true), Name: f.Text("name", "Name", 60, true), Next: int(f.Int("next", "Next number", 1, 999999, true)),
		Reviewers: int(f.Int("reviewers", "People who check the content", 0, 5, true)), Approvers: int(f.Int("approvers", "Quality signatures", 1, 3, true)),
		ReviewMonths: int(f.Int("review_months", "Months", 0, 120, true)), ReadDays: int(f.Int("read_days", "Days to read", 0, 365, true)), Active: f.Bool("active")}
	for _, r := range t.Prefix {
		if (r < 'A' || r > 'Z') && (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '-' {
			f.Fail("prefix", "Use only letters, digits and hyphens.")
		}
	}
	t.ID = id
	if f.OK() {
		_, err := h.svc.SaveType(c.Actor(), t)
		if err == nil {
			return c.Redirect("/types", "ok", "Document type saved.")
		}
		if !f.Absorb(err) {
			return err
		}
	}
	return c.RenderInvalid("type_form", "Document type", typeData{f, id})
}

func (h *handler) groupList(c *web.Ctx) error {
	list, err := h.svc.Groups()
	if err != nil {
		return err
	}
	return c.Render("groups", "Reader groups", list)
}

type groupData struct {
	domain.GroupView
	F     *web.Form
	Users []web.Option
}

func (h *handler) groupShow(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	d := groupData{F: web.NewForm(nil)}
	if d.GroupView, err = h.svc.GroupDetail(id); err != nil {
		return err
	}
	in := map[string]bool{}
	for _, m := range d.Members {
		in[m.Member.Username] = true
	}
	if d.Users, err = h.people(auth.Viewer, func(u string) bool { return in[u] }); err != nil {
		return err
	}
	return c.Render("group", d.Group.Name, d)
}

func (h *handler) groupNew(c *web.Ctx) error {
	return c.Render("group_form", "New reader group", web.NewForm(nil))
}

func (h *handler) groupEdit(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	g, err := h.svc.GroupDetail(id)
	if err != nil {
		return err
	}
	return c.Render("group_form", "Rename "+g.Group.Name, web.NewForm(map[string]string{"name": g.Group.Name}))
}

func (h *handler) groupSave(c *web.Ctx) error {
	id, err := pathID(c)
	if err != nil {
		return err
	}
	f := c.Form()
	g := domain.Group{Name: f.Text("name", "Name", 60, true)}
	g.ID = id
	if f.OK() {
		id, err := h.svc.SaveGroup(c.Actor(), g)
		if err == nil {
			return c.Redirect(fmt.Sprintf("/groups/%d", id), "ok", "Group saved.")
		}
		if !f.Absorb(err) {
			return err
		}
	}
	return c.RenderInvalid("group_form", "Reader group", f)
}

func (h *handler) memberAdd(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	f := c.Form()
	name := f.Get("username")
	if name == "" {
		return fault.Invalid("", "Choose a user from the list.")
	}
	if err := h.svc.AddMember(c.Actor(), id, name); err != nil {
		return err
	}
	return c.Redirect(fmt.Sprintf("/groups/%d", id), "ok", "Reader added.")
}

func (h *handler) memberRemove(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	group, err := h.svc.RemoveMember(c.Actor(), id)
	if err != nil {
		return err
	}
	return c.Redirect(fmt.Sprintf("/groups/%d", group), "ok", "Reader removed.")
}
