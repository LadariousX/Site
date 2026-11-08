package handlers

import (
	"bytes"
	"testing"
	"time"

	authmodels "site/auth/models"
	"site/link-manager/models"

	"github.com/xuri/excelize/v2"
)

func TestShowsRequestIPsOnlyForSiteOwner(t *testing.T) {
	if !showsRequestIPs(&authmodels.User{Email: authmodels.OwnerEmail}) {
		t.Error("site owner should see IPs")
	}
	if showsRequestIPs(&authmodels.User{Email: "someone@example.com"}) {
		t.Error("other accounts should not see IPs")
	}
}

func buildWorkbook(t *testing.T, includeIP bool, reqs ...models.LinkRequest) *excelize.File {
	t.Helper()
	book, err := newRequestsWorkbook(includeIP)
	if err != nil {
		t.Fatal(err)
	}
	defer book.Close()
	for _, req := range reqs {
		if err := book.add(req); err != nil {
			t.Fatal(err)
		}
	}
	var buf bytes.Buffer
	if err := book.writeTo(&buf); err != nil {
		t.Fatal(err)
	}
	f, err := excelize.OpenReader(&buf)
	if err != nil {
		t.Fatalf("workbook doesn't open: %v", err)
	}
	t.Cleanup(func() { f.Close() })
	return f
}

func TestRequestsWorkbook(t *testing.T) {
	at := time.Date(2026, 11, 7, 6, 21, 11, 0, time.UTC)
	req := models.LinkRequest{
		CreatedAt: at, IP: "203.0.113.9", Location: "US", Method: "GET",
		Path: "/l/mine\x01", Status: 302, UserAgent: `=HYPERLINK("http://evil","x")`,
	}

	f := buildWorkbook(t, true, req)
	rows, err := f.GetRows(requestsSheet)
	if err != nil {
		t.Fatal(err)
	}
	wantHeader := []string{"Time (UTC)", "IP", "Location", "Method", "Path", "Status", "Referrer", "User agent"}
	if len(rows) != 2 || len(rows[0]) != len(wantHeader) {
		t.Fatalf("rows = %q", rows)
	}
	for i, want := range wantHeader {
		if rows[0][i] != want {
			t.Errorf("header %d = %q, want %q", i, rows[0][i], want)
		}
	}
	if got := rows[1][0]; got != "2026-11-07 06:21:11" {
		t.Errorf("time cell = %q", got)
	}
	if got := rows[1][1]; got != "203.0.113.9" {
		t.Errorf("IP cell = %q", got)
	}
	if typ, _ := f.GetCellType(requestsSheet, "F2"); typ != excelize.CellTypeNumber && typ != excelize.CellTypeUnset {
		t.Errorf("status cell type = %v, want a number", typ)
	}
	if formula, _ := f.GetCellFormula(requestsSheet, "H2"); formula != "" {
		t.Errorf("user agent became a formula: %q", formula)
	}
	if got := rows[1][7]; got != req.UserAgent {
		t.Errorf("user agent cell = %q", got)
	}

	f = buildWorkbook(t, false, req)
	rows, _ = f.GetRows(requestsSheet)
	for _, row := range rows {
		for _, cell := range row {
			if cell == "IP" || cell == req.IP {
				t.Fatalf("IP present in another account's workbook: %q", rows)
			}
		}
	}
}
