// Command controlled-document-system-for-gmp takes procedures from the draft
// to the approved version in force and keeps who has read them.
package main

import (
	"log"
	"os"

	"zenvosoft.com/controlled-document-system-for-gmp/internal/domain"
	"zenvosoft.com/controlled-document-system-for-gmp/internal/handlers"
	"zenvosoft.com/controlled-document-system-for-gmp/internal/platform/auth"
	"zenvosoft.com/controlled-document-system-for-gmp/internal/platform/web"
	"zenvosoft.com/controlled-document-system-for-gmp/ui"
)

func main() {
	app, err := web.New(web.Config{
		Name:    "Controlled Document System for GMP",
		Tagline: "One version in force, signed, and read by the people who need it",
		Accent:  "#0e7490",
		Port:    8089,
		RoleNames: map[string]string{
			auth.Viewer:     "Reader",
			auth.Operator:   "Author",
			auth.Supervisor: "Quality",
		},
		Nav: []web.NavItem{
			{Label: "My work", Path: "/dashboard", Role: auth.Viewer},
			{Label: "Documents", Path: "/documents", Role: auth.Viewer},
			{Label: "Periodic reviews", Path: "/reviews", Role: auth.Operator},
			{Label: "Printed copies", Path: "/copies", Role: auth.Operator},
			{Label: "Reader groups", Path: "/groups", Role: auth.Operator},
			{Label: "Document types", Path: "/types", Role: auth.Operator},
			{Label: "Reports", Path: "/reports", Role: auth.Operator},
			{Label: "Settings", Path: "/settings", Role: auth.Supervisor},
		},
		Templates: ui.Templates,
		Static:    ui.Static,
	})
	if err != nil {
		log.Fatal(err)
	}
	dir := os.Getenv("DATA_DIR")
	if dir == "" {
		dir = "data"
	}
	svc, err := domain.New(app.DB, app.Audit, app.Auth.Users, dir)
	if err != nil {
		log.Fatal(err)
	}
	handlers.Register(app, svc)
	if err := app.Run(); err != nil {
		log.Fatal(err)
	}
}
