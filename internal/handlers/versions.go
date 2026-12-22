package handlers

import (
	"fmt"
	"mime"
	"net/http"
	"strconv"

	"zenvosoft.com/controlled-document-system-for-gmp/internal/domain"
	"zenvosoft.com/controlled-document-system-for-gmp/internal/platform/auth"
	"zenvosoft.com/controlled-document-system-for-gmp/internal/platform/fault"
	"zenvosoft.com/controlled-document-system-for-gmp/internal/platform/web"
)

// upload returns the attached file or nil.
func upload(c *web.Ctx) *domain.Upload {
	raw, err := c.Upload("file")
	if err != nil || len(raw) == 0 {
		return nil
	}
	return &domain.Upload{Name: c.R.MultipartForm.File["file"][0].Filename, Data: raw}
}

type versionData struct {
	domain.VersionView
	F        *web.Form
	Experts  []web.Option // who may take over an open signature
	Authors  []web.Option // who may take over a draft
	Quality  []web.Option
	Attached int64 // size in KB
}

func (h *handler) version(c *web.Ctx) (versionData, error) {
	d := versionData{F: web.NewForm(nil)}
	id, err := c.PathID()
	if err != nil {
		return d, err
	}
	if d.VersionView, err = h.svc.VersionDetail(viewer(c), id); err != nil {
		return d, err
	}
	d.F.Values.Set("effective", string(d.Propose))
	d.Attached = (d.Version.FileSize + 1023) / 1024
	if (d.Version.State == domain.StateReview || d.Version.State == domain.StateDraft) && c.User.Can(auth.Supervisor) {
		if d.Experts, err = h.people(auth.Operator, d.Touched); err != nil {
			return d, err
		}
		if d.Quality, err = h.people(auth.Supervisor, d.Touched); err != nil {
			return d, err
		}
		d.Authors, err = h.people(auth.Operator, func(u string) bool { return u == d.Version.Author })
	}
	return d, err
}

func (h *handler) versionShow(c *web.Ctx) error {
	d, err := h.version(c)
	if err != nil {
		return err
	}
	return c.Render("version", fmt.Sprintf("%s version %d", d.Doc.Number, d.Version.Number), d)
}

type printData struct {
	domain.VersionView
	Copy domain.Copy
	URL  string
}

func (h *handler) versionPrint(c *web.Ctx) error {
	d, err := h.version(c)
	if err != nil {
		return err
	}
	return c.Render("print", fmt.Sprintf("%s version %d", d.Doc.Number, d.Version.Number), printData{VersionView: d.VersionView})
}

func (h *handler) copyPrint(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	k, err := h.svc.CopyVersion(id)
	if err != nil {
		return err
	}
	if k.State != domain.CopyOut {
		return fault.Invalid("", "This copy is closed. Issue a new one.")
	}
	v, err := h.svc.VersionDetail(viewer(c), k.VersionID)
	if err != nil {
		return err
	}
	if v.State != domain.StateInForce {
		return fault.Invalid("", "Version %d is no longer in force. Collect this copy.", v.Version.Number)
	}
	return c.Render("print", fmt.Sprintf("%s copy %d", v.Doc.Number, k.Number), printData{VersionView: v, Copy: k})
}

func (h *handler) versionFile(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	name, kind, data, inline, err := h.svc.File(viewer(c), id)
	if err != nil {
		return err
	}
	how := "attachment"
	if inline {
		how = "inline"
	}
	head := c.W.Header()
	head.Set("Content-Type", kind)
	head.Set("Content-Disposition", mime.FormatMediaType(how, map[string]string{"filename": name}))
	head.Set("Content-Length", strconv.Itoa(len(data)))
	head.Set("X-Content-Type-Options", "nosniff")
	c.W.WriteHeader(http.StatusOK)
	_, err = c.W.Write(data)
	return err
}

func (h *handler) versionChanges(c *web.Ctx) error {
	d, err := h.version(c)
	if err != nil {
		return err
	}
	if d.Previous.ID == 0 {
		return fault.Invalid("", "There is no earlier version to compare with.")
	}
	lines, ok := domain.Compare(d.Previous.Body, d.Version.Body)
	return c.Render("changes", d.Doc.Number+" changes", struct {
		domain.VersionView
		Lines   []domain.Change
		TooLong bool
	}{d.VersionView, lines, !ok})
}

type editData struct {
	F    *web.Form
	V    domain.VersionView
	Seen string
}

func (h *handler) versionEdit(c *web.Ctx) error {
	d, err := h.version(c)
	if err != nil {
		return err
	}
	v := d.Version
	if v.State != domain.StateDraft {
		return fault.Invalid("", "Version %d is not a draft and cannot be changed.", v.Number)
	}
	f := web.NewForm(map[string]string{"title": v.Title, "reason": v.Reason, "changes": v.Changes, "body": v.Body})
	if v.Reading {
		f.Values.Set("reading", "on")
	}
	return c.Render("version_edit", "Edit "+d.Doc.Number, editData{f, d.VersionView, fmt.Sprint(v.Meta.Version)})
}

func (h *handler) versionSave(c *web.Ctx) error {
	d, err := h.version(c)
	if err != nil {
		return err
	}
	f := c.Form()
	e := domain.Edit{ID: d.Version.ID, Title: f.Text("title", "Title", 150, true), Reason: f.Text("reason", "Reason", 500, true), Changes: f.Text("changes", "What changed", 1000, false),
		Body: f.Text("body", "Text", 200_000, false), Reading: f.Bool("reading"), DropFile: f.Bool("drop_file"), Attachment: upload(c)}
	e.Seen, _ = strconv.ParseInt(f.Get("seen"), 10, 64)
	if f.OK() {
		err := h.svc.SaveDraft(c.Actor(), e)
		if err == nil {
			return c.Redirect(versionURL(e.ID), "ok", "Draft saved.")
		}
		if !f.Absorb(err) {
			return err
		}
	}
	return c.RenderInvalid("version_edit", "Edit "+d.Doc.Number, editData{f, d.VersionView, f.Get("seen")})
}

type submitData struct {
	versionData
	Reviewers []string // field names
	Approvers []string
	ForReview []web.Option
	ForQA     []web.Option
}

func (h *handler) submitData(c *web.Ctx) (submitData, error) {
	var d submitData
	var err error
	if d.versionData, err = h.version(c); err != nil {
		return d, err
	}
	if d.Version.State != domain.StateDraft {
		return d, fault.Invalid("", "Version %d is not a draft.", d.Version.Number)
	}
	for i := range d.Type.Reviewers {
		d.Reviewers = append(d.Reviewers, fmt.Sprintf("reviewer%d", i+1))
	}
	for i := range d.Type.Approvers {
		d.Approvers = append(d.Approvers, fmt.Sprintf("approver%d", i+1))
	}
	if d.ForReview, err = h.people(auth.Operator, d.Touched); err != nil {
		return d, err
	}
	d.ForQA, err = h.people(auth.Supervisor, d.Touched)
	return d, err
}

func (h *handler) submitForm(c *web.Ctx) error {
	d, err := h.submitData(c)
	if err != nil {
		return err
	}
	return c.Render("submit", "Submit "+d.Doc.Number, d)
}

func (h *handler) submit(c *web.Ctx) error {
	d, err := h.submitData(c)
	if err != nil {
		return err
	}
	f := c.Form()
	d.F = f
	var reviewers, approvers []string
	for _, n := range d.Reviewers {
		reviewers = append(reviewers, f.Text(n, "Person", 60, true))
	}
	for _, n := range d.Approvers {
		approvers = append(approvers, f.Text(n, "Person", 60, true))
	}
	note := f.Text("note", "Note", 300, false)
	if f.OK() {
		if err = h.sign(c, f); err == nil {
			err = h.svc.Submit(c.Actor(), d.Version.ID, reviewers, approvers, note)
		}
		if err == nil {
			return c.Redirect(versionURL(d.Version.ID), "ok", "Signed and submitted.")
		}
		if !f.Absorb(err) {
			return err
		}
	}
	return c.RenderInvalid("submit", "Submit "+d.Doc.Number, d)
}

// step runs a small form on the page of a version.
func (h *handler) step(c *web.Ctx, signed bool, done string, do func(id int64, f *web.Form) error) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	f := c.Form()
	if signed {
		if err := h.sign(c, f); err != nil {
			return err
		}
	}
	if err := do(id, f); err != nil {
		return err
	}
	return c.Redirect(versionURL(id), "ok", done)
}

func (h *handler) versionSign(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	f := c.Form()
	day, note := formDay(f, "effective", "First day in force", false), f.Text("note", "Note", 300, false)
	if !f.OK() {
		return formFault(f)
	}
	if err := h.sign(c, f); err != nil {
		return err
	}
	approved, err := h.svc.Sign(c.Actor(), id, day, note)
	if err != nil {
		return err
	}
	if approved {
		return c.Redirect(versionURL(id), "ok", "Signed. The version is approved and applies from "+day.Text()+".")
	}
	return c.Redirect(versionURL(id), "ok", "Signed.")
}

// reasoned is a step that needs only a reason.
func (h *handler) reasoned(c *web.Ctx, signed bool, done string, do func(actor string, id int64, reason string) error) error {
	return h.step(c, signed, done, func(id int64, f *web.Form) error {
		reason := f.Text("reason", "Reason", 500, true)
		if !f.OK() {
			return formFault(f)
		}
		return do(c.Actor(), id, reason)
	})
}

func (h *handler) versionReject(c *web.Ctx) error {
	return h.reasoned(c, true, "Rejected. The author can change the draft again.", h.svc.Reject)
}

func (h *handler) versionRecall(c *web.Ctx) error {
	return h.reasoned(c, false, "Taken back. It is a draft again.", h.svc.Recall)
}

func (h *handler) versionDrop(c *web.Ctx) error {
	return h.reasoned(c, false, "The draft is given up and stays in the history.", h.svc.Drop)
}

func (h *handler) versionAuthor(c *web.Ctx) error {
	return h.step(c, false, "The draft has a new author.", func(id int64, f *web.Form) error {
		name, reason := f.Text("username", "Author", 60, true), f.Text("reason", "Reason", 300, true)
		if !f.OK() {
			return formFault(f)
		}
		return h.svc.HandOver(c.Actor(), id, name, reason)
	})
}

func (h *handler) comment(c *web.Ctx) error {
	return h.step(c, false, "Comment added.", func(id int64, f *web.Form) error {
		place, text := f.Text("place", "Place", 80, false), f.Text("text", "Comment", 1000, true)
		if !f.OK() {
			return formFault(f)
		}
		return h.svc.AddComment(c.Actor(), id, place, text)
	})
}

func (h *handler) answer(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	f := c.Form()
	text := f.Text("answer", "Answer", 1000, true)
	if !f.OK() {
		return formFault(f)
	}
	v, err := h.svc.AnswerComment(c.Actor(), id, text)
	if err != nil {
		return err
	}
	return c.Redirect(versionURL(v), "ok", "Answer saved.")
}

func (h *handler) confirm(c *web.Ctx) error {
	return h.step(c, true, "Confirmed. Thank you.", func(id int64, f *web.Form) error {
		if !f.Bool("read") {
			return fault.Invalid("", "Tick the statement before you confirm.")
		}
		return h.svc.Confirm(c.Actor(), id)
	})
}

func (h *handler) replace(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	f := c.Form()
	name, reason := f.Text("username", "Person", 60, true), f.Text("reason", "Reason", 300, true)
	if !f.OK() {
		return formFault(f)
	}
	v, err := h.svc.Replace(c.Actor(), id, name, reason)
	if err != nil {
		return err
	}
	return c.Redirect(versionURL(v), "ok", "Signature given to "+name+".")
}

func (h *handler) copyIssue(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	f := c.Form()
	holder, place := f.Text("holder", "Holder", 80, true), f.Text("place", "Place", 80, true)
	if !f.OK() {
		return formFault(f)
	}
	k, err := h.svc.IssueCopy(c.Actor(), id, holder, place)
	if err != nil {
		return err
	}
	return c.Redirect(fmt.Sprintf("/copies/%d/print", k), "ok", "Copy issued. Print this page now.")
}

func (h *handler) copyList(c *web.Ctx) error {
	rows, err := h.svc.Copies(c.Query("q"), c.Query("state"))
	if err != nil {
		return err
	}
	rows, p := web.Paginate(c, rows, 50)
	return c.Render("copies", "Printed copies", struct {
		Rows   []domain.CopyRow
		Pager  web.Pager
		Search string
		State  string
		States []web.Option
	}{rows, p, c.Query("q"), c.Query("state"), []web.Option{{Value: "recall", Label: "To collect"}, {Value: domain.CopyOut, Label: "Handed out"}, {Value: domain.CopyReturned, Label: "Returned"}, {Value: domain.CopyDestroyed, Label: "Destroyed"}, {Value: domain.CopyLost, Label: "Lost"}}})
}

func (h *handler) copyClose(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	f := c.Form()
	note := f.Text("note", "Note", 300, false)
	if !f.OK() {
		return formFault(f)
	}
	if err := h.svc.CloseCopy(c.Actor(), id, f.Get("state"), note); err != nil {
		return err
	}
	return c.Redirect("/copies", "ok", "Copy closed.")
}
