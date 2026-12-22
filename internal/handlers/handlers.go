// Package handlers connects HTTP routes to the document service.
package handlers

import (
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"zenvosoft.com/controlled-document-system-for-gmp/internal/domain"
	"zenvosoft.com/controlled-document-system-for-gmp/internal/platform/auth"
	"zenvosoft.com/controlled-document-system-for-gmp/internal/platform/fault"
	"zenvosoft.com/controlled-document-system-for-gmp/internal/platform/web"
)

type handler struct {
	svc  *domain.Service
	auth *auth.Service
}

// Register adds every route of the application.
func Register(app *web.App, svc *domain.Service) {
	h := &handler{svc: svc, auth: app.Auth}

	app.Page("GET /dashboard", auth.Viewer, h.work)

	app.Page("GET /documents", auth.Viewer, h.documentList)
	app.Page("GET /documents.csv", auth.Viewer, h.documentCSV)
	app.Page("GET /documents/new", auth.Operator, h.documentNew)
	app.Page("POST /documents/new", auth.Operator, h.documentCreate)
	app.Page("GET /documents/takeover", auth.Supervisor, h.takeoverForm)
	app.Page("POST /documents/takeover", auth.Supervisor, h.takeoverSave)
	app.Page("GET /documents/{id}", auth.Viewer, h.documentShow)
	app.Page("GET /documents/{id}/edit", auth.Supervisor, h.documentEdit)
	app.Page("POST /documents/{id}/edit", auth.Supervisor, h.documentSave)
	app.Page("GET /documents/{id}/readers.csv", auth.Operator, h.readerCSV)
	app.Page("POST /documents/{id}/revise", auth.Operator, h.revise)
	app.Page("POST /documents/{id}/withdraw", auth.Supervisor, h.withdraw)
	app.Page("POST /documents/{id}/reviewed", auth.Operator, h.reviewed)
	app.Page("POST /documents/{id}/groups", auth.Supervisor, h.distribute)
	app.Page("POST /distributions/{id}/end", auth.Supervisor, h.distributeEnd)
	app.Page("POST /documents/{id}/references", auth.Operator, h.refer)
	app.Page("POST /references/{id}/delete", auth.Operator, h.unrefer)

	app.Page("GET /versions/{id}", auth.Viewer, h.versionShow)
	app.Page("GET /versions/{id}/file", auth.Viewer, h.versionFile)
	app.Page("GET /versions/{id}/changes", auth.Viewer, h.versionChanges)
	app.Page("GET /versions/{id}/print", auth.Viewer, h.versionPrint)
	app.Page("GET /versions/{id}/edit", auth.Operator, h.versionEdit)
	app.Page("POST /versions/{id}/edit", auth.Operator, h.versionSave)
	app.Page("GET /versions/{id}/submit", auth.Operator, h.submitForm)
	app.Page("POST /versions/{id}/submit", auth.Operator, h.submit)
	app.Page("POST /versions/{id}/sign", auth.Operator, h.versionSign)
	app.Page("POST /versions/{id}/reject", auth.Operator, h.versionReject)
	app.Page("POST /versions/{id}/recall", auth.Operator, h.versionRecall)
	app.Page("POST /versions/{id}/drop", auth.Operator, h.versionDrop)
	app.Page("POST /versions/{id}/author", auth.Supervisor, h.versionAuthor)
	app.Page("POST /versions/{id}/comments", auth.Operator, h.comment)
	app.Page("POST /versions/{id}/confirm", auth.Viewer, h.confirm)
	app.Page("POST /versions/{id}/copies", auth.Operator, h.copyIssue)
	app.Page("POST /comments/{id}/answer", auth.Operator, h.answer)
	app.Page("POST /signatures/{id}/replace", auth.Supervisor, h.replace)

	app.Page("GET /copies", auth.Operator, h.copyList)
	app.Page("GET /copies/{id}/print", auth.Operator, h.copyPrint)
	app.Page("POST /copies/{id}/close", auth.Operator, h.copyClose)

	app.Page("GET /reviews", auth.Operator, h.reviewList)

	app.Page("GET /groups", auth.Operator, h.groupList)
	app.Page("GET /groups/new", auth.Supervisor, h.groupNew)
	app.Page("POST /groups/new", auth.Supervisor, h.groupSave)
	app.Page("GET /groups/{id}", auth.Operator, h.groupShow)
	app.Page("GET /groups/{id}/edit", auth.Supervisor, h.groupEdit)
	app.Page("POST /groups/{id}/edit", auth.Supervisor, h.groupSave)
	app.Page("POST /groups/{id}/members", auth.Supervisor, h.memberAdd)
	app.Page("POST /members/{id}/remove", auth.Supervisor, h.memberRemove)

	app.Page("GET /types", auth.Operator, h.typeList)
	app.Page("GET /types/new", auth.Supervisor, h.typeNew)
	app.Page("POST /types/new", auth.Supervisor, h.typeSave)
	app.Page("GET /types/{id}/edit", auth.Supervisor, h.typeEdit)
	app.Page("POST /types/{id}/edit", auth.Supervisor, h.typeSave)

	app.Page("GET /reports", auth.Operator, h.reports)
	app.Page("GET /readings.csv", auth.Operator, h.readingCSV)
	app.Page("GET /integrity", auth.Supervisor, h.integrity)
	app.Page("GET /settings", auth.Supervisor, h.settingsForm)
	app.Page("POST /settings", auth.Supervisor, h.settingsSave)

	h.registerAPI(app)
}

func viewer(c *web.Ctx) domain.Viewer {
	return domain.Viewer{Username: c.Actor(), Author: c.User.Can(auth.Operator), Quality: c.User.Can(auth.Supervisor)}
}

// formFault turns the errors of a small form into one message.
func formFault(f *web.Form) error {
	msgs := make([]string, 0, len(f.Errors))
	for _, m := range f.Errors {
		msgs = append(msgs, m)
	}
	sort.Strings(msgs)
	return fault.Invalid("", "%s", strings.Join(msgs, " "))
}

func formDay(f *web.Form, name, label string, required bool) domain.Day {
	return domain.DayOf(f.Date(name, label, required))
}

// pathID reads the ID of an edit page and gives 0 on a page for a new record.
func pathID(c *web.Ctx) (int64, error) {
	if c.R.PathValue("id") == "" {
		return 0, nil
	}
	return c.PathID()
}

// sign checks the password again, so that nobody signs at a screen that a
// colleague left open. Wrong attempts are limited like those of the sign-in.
func (h *handler) sign(c *web.Ctx, f *web.Form) error {
	v, err := h.svc.Settings()
	if err != nil || !v.Password {
		return err
	}
	token, err := h.auth.Login(c.Actor(), f.Values.Get("password"), "signature")
	switch {
	case errors.Is(err, auth.ErrBadLogin):
		return fault.Invalid("", "The password is wrong. Nothing was signed.")
	case errors.Is(err, auth.ErrLocked):
		return fault.Invalid("", "Too many wrong passwords. Try again in a few minutes.")
	case err != nil:
		return err
	}
	h.auth.Logout(token) // only the check was wanted, not a session
	return nil
}

func options(values []string) []web.Option {
	out := make([]web.Option, len(values))
	for i, v := range values {
		out[i] = web.Option{Value: v, Label: v}
	}
	return out
}

// people lists active users with at least a role, by name.
func (h *handler) people(role string, leave func(string) bool) ([]web.Option, error) {
	all, err := h.svc.People()
	if err != nil {
		return nil, err
	}
	var out []web.Option
	for _, u := range all {
		if u.Can(role) && (leave == nil || !leave(u.Username)) {
			out = append(out, web.Option{Value: u.Username, Label: u.Name + " (" + u.Username + ")"})
		}
	}
	slices.SortFunc(out, func(a, b web.Option) int { return strings.Compare(a.Label, b.Label) })
	return out, nil
}

func (h *handler) typeOptions() ([]web.Option, error) {
	list, err := h.svc.Types(true)
	out := make([]web.Option, len(list))
	for i, t := range list {
		out[i] = web.Option{Value: fmt.Sprint(t.ID), Label: t.Label()}
	}
	return out, err
}

func yes(v bool) string {
	if v {
		return "yes"
	}
	return "no"
}

func versionURL(id int64) string  { return fmt.Sprintf("/versions/%d", id) }
func documentURL(id int64) string { return fmt.Sprintf("/documents/%d", id) }

func (h *handler) work(c *web.Ctx) error {
	w, err := h.svc.Work(viewer(c))
	if err != nil {
		return err
	}
	return c.Render("work", "My work", w)
}

func (h *handler) reviewList(c *web.Ctx) error {
	rows, err := h.svc.ReviewRows()
	if err != nil {
		return err
	}
	v, err := h.svc.Settings()
	if err != nil {
		return err
	}
	rows, p := web.Paginate(c, rows, 50)
	return c.Render("reviews", "Periodic reviews", struct {
		Rows  []domain.Row
		Pager web.Pager
		Soon  domain.Day
	}{rows, p, domain.Today().Add(v.WarnDays)})
}

func (h *handler) reports(c *web.Ctx) error {
	f := web.NewForm(nil)
	from, to := domain.Today().AddMonths(-12), domain.Today()
	if c.Query("from") != "" || c.Query("to") != "" {
		f.Values = c.R.URL.Query()
		from, to = formDay(f, "from", "From", true), formDay(f, "to", "To", true)
		if f.OK() && from > to {
			f.Fail("to", "The end is before the start.")
		}
	} else {
		f.Values.Set("from", string(from))
		f.Values.Set("to", string(to))
	}
	d := struct {
		F      *web.Form
		R      domain.Report
		States []web.Point
	}{F: f}
	if f.OK() {
		var err error
		if d.R, err = h.svc.Report(from, to); err != nil {
			return err
		}
		for _, s := range []string{domain.StateInForce, domain.StateWaiting, domain.StateDraft, domain.StateReview, domain.StateWithdrawn, domain.StateDropped} {
			if n := d.R.ByState[s]; n > 0 {
				d.States = append(d.States, web.Point{Label: domain.StateLabel(s), Value: float64(n)})
			}
		}
	}
	return c.Render("reports", "Reports", d)
}

func (h *handler) integrity(c *web.Ctx) error {
	n, bad, err := h.svc.Integrity()
	if err != nil {
		return err
	}
	return c.Render("integrity", "Check of signed content", struct {
		Checked int
		Bad     []domain.Damage
		At      time.Time
	}{n, bad, time.Now()})
}

func (h *handler) settingsForm(c *web.Ctx) error {
	v, err := h.svc.Settings()
	if err != nil {
		return err
	}
	f := web.NewForm(map[string]string{"site": v.Site, "statement": v.Statement, "footer": v.Footer, "warn_days": fmt.Sprint(v.WarnDays)})
	if v.Password {
		f.Values.Set("password", "on")
	}
	return c.Render("settings", "Settings", f)
}

func (h *handler) settingsSave(c *web.Ctx) error {
	f := c.Form()
	v := domain.Settings{Site: f.Text("site", "Site", 100, false), Statement: f.Text("statement", "Statement", 500, true),
		Footer: f.Text("footer", "Footer", 200, true), WarnDays: int(f.Int("warn_days", "Days", 0, 365, true)), Password: f.Bool("password")}
	if f.OK() {
		err := h.svc.SaveSettings(c.Actor(), v)
		if err == nil {
			return c.Redirect("/settings", "ok", "Settings saved.")
		}
		if !f.Absorb(err) {
			return err
		}
	}
	return c.RenderInvalid("settings", "Settings", f)
}
