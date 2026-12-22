package handlers

import (
	"fmt"
	"net/http"
	"strconv"

	"zenvosoft.com/controlled-document-system-for-gmp/internal/domain"
	"zenvosoft.com/controlled-document-system-for-gmp/internal/platform/auth"
	"zenvosoft.com/controlled-document-system-for-gmp/internal/platform/fault"
	"zenvosoft.com/controlled-document-system-for-gmp/internal/platform/web"
)

func (h *handler) registerAPI(app *web.App) {
	app.API("GET /api/v1/documents", auth.Viewer, h.apiList)
	app.API("GET /api/v1/documents/{number}", auth.Viewer, h.apiDocument)
	app.API("GET /api/v1/documents/{number}/check", auth.Viewer, h.apiCheck)
	app.API("GET /api/v1/readings", auth.Operator, h.apiReadings)
	app.API("PUT /api/v1/groups/{id}/members/{username}", auth.Supervisor, h.apiMember)
}

type apiVersion struct {
	Version   int        `json:"version"`
	Title     string     `json:"title"`
	Effective domain.Day `json:"in_force_from"`
	Checksum  string     `json:"content_sha256"`
	FileSum   string     `json:"file_sha256,omitempty"`
	FileName  string     `json:"file_name,omitempty"`
	Page      string     `json:"page"`
}

type apiDocument struct {
	Number     string      `json:"number"`
	Department string      `json:"department"`
	Withdrawn  domain.Day  `json:"withdrawn_from,omitempty"`
	InForce    *apiVersion `json:"in_force"`
	Next       *apiVersion `json:"next"`
}

func toAPI(v domain.Version) *apiVersion {
	if v.ID == 0 {
		return nil
	}
	return &apiVersion{v.Number, v.Title, v.Effective, v.ContentSum, v.FileSum, v.FileName, versionURL(v.ID)}
}

// apiList gives the documents in force or approved, for the start page of
// another system.
func (h *handler) apiList(c *web.Ctx) error {
	rows, err := h.svc.Documents(domain.Viewer{Username: c.Actor()}, h.filter(c))
	if err != nil {
		return err
	}
	out := []apiDocument{}
	for _, r := range rows {
		d := apiDocument{Number: r.Doc.Number, Department: r.Doc.Department, Withdrawn: r.Doc.Withdrawn, Next: toAPI(r.Waiting)}
		if r.State == domain.StateInForce {
			d.InForce = toAPI(r.Version)
		}
		out = append(out, d)
	}
	return c.JSON(http.StatusOK, out)
}

func (h *handler) apiDocument(c *web.Ctx) error {
	d, cur, next, err := h.svc.Lookup(c.R.PathValue("number"))
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, apiDocument{d.Number, d.Department, d.Withdrawn, toAPI(cur), toAPI(next)})
}

// apiCheck answers whether a version, for example the one printed on a batch
// record, is the one in force.
func (h *handler) apiCheck(c *web.Ctx) error {
	n, err := strconv.Atoi(c.Query("version"))
	if err != nil {
		return fault.Invalid("", "Give the version as a number.")
	}
	d, cur, _, err := h.svc.Lookup(c.R.PathValue("number"))
	if err != nil {
		return err
	}
	out := struct {
		Number  string `json:"number"`
		Version int    `json:"version"`
		InForce bool   `json:"in_force"`
		Reason  string `json:"reason"`
	}{Number: d.Number, Version: n, InForce: cur.ID != 0 && cur.Number == n}
	switch {
	case out.InForce:
		out.Reason = "In force from " + cur.Effective.Text() + "."
	case cur.ID == 0:
		out.Reason = "No version of this document is in force today."
	default:
		out.Reason = fmt.Sprintf("Version %d is in force today.", cur.Number)
	}
	return c.JSON(http.StatusOK, out)
}

type apiReading struct {
	Number    string     `json:"number"`
	Version   int        `json:"version"`
	Username  string     `json:"username"`
	Name      string     `json:"name"`
	Due       domain.Day `json:"read_by"`
	Confirmed domain.Day `json:"confirmed_on,omitempty"`
	Late      bool       `json:"overdue"`
}

func (h *handler) apiReadings(c *web.Ctx) error {
	list, err := h.svc.Readings(c.Query("open") != "")
	if err != nil {
		return err
	}
	out := []apiReading{}
	for _, t := range list {
		if u := c.Query("username"); u == "" || u == t.Username {
			out = append(out, apiReading{t.Doc.Number, t.Version.Number, t.Username, t.Name, t.Due, domain.DayOf(t.Confirmed.CreatedAt), t.Late()})
		}
	}
	return c.JSON(http.StatusOK, out)
}

// apiMember puts a user into a reader group. Sent twice, it changes nothing.
func (h *handler) apiMember(c *web.Ctx) error {
	id, err := c.PathID()
	if err != nil {
		return err
	}
	name := c.R.PathValue("username")
	g, err := h.svc.GroupDetail(id)
	if err != nil {
		return err
	}
	added := true
	for _, m := range g.Members {
		if m.Member.Username == name {
			added = false
		}
	}
	if added {
		if err := h.svc.AddMember(c.Actor(), id, name); err != nil {
			return err
		}
	}
	return c.JSON(http.StatusOK, map[string]any{"group": g.Group.Name, "username": name, "added": added})
}
