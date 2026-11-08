package handlers

import (
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"

	authmodels "site/auth/models"
	"site/link-manager/linkmanager"
	"site/link-manager/models"

	"github.com/xuri/excelize/v2"
)

// maxRequestsShown limits the page's table; the download has every row.
const maxRequestsShown = 500

type linkRequestsPageData struct {
	LinkID   uint
	Alias    string
	ShortURL string
	Total    int64
	Shown    int
	ShowIP   bool
	Requests []models.LinkRequest

	RetentionDays int
}

// showsRequestIPs reports whether a user sees the IP column. Only the site
// owner's requests have IPs recorded.
func showsRequestIPs(user *authmodels.User) bool {
	return user.Email == authmodels.OwnerEmail
}

// ownedLink loads the {id} link and its signed-in owner. Any other user gets
// the same 404 as a missing link. It writes the response and returns false
// when the request shouldn't continue.
func (h *Handlers) ownedLink(w http.ResponseWriter, r *http.Request) (models.Link, *authmodels.User, bool) {
	var link models.Link

	id, err := linkmanager.ParseLinkID(r.PathValue("id"))
	if err != nil {
		http.Error(w, "invalid link id", http.StatusBadRequest)
		return link, nil, false
	}

	user := CurrentUser(h.DB, r)
	if user == nil {
		http.Redirect(w, r, "/login?redirect="+url.QueryEscape(r.URL.Path), http.StatusFound)
		return link, nil, false
	}

	if err := h.DB.First(&link, id).Error; err != nil || link.UserID == nil || *link.UserID != user.ID {
		http.Error(w, "link not found", http.StatusNotFound)
		return link, nil, false
	}

	// These responses hold visitors' IP addresses, so Cloudflare must never
	// cache them.
	w.Header().Set("Cache-Control", "private, no-store")
	return link, user, true
}

func (h *Handlers) LinkRequestsPageHandler(w http.ResponseWriter, r *http.Request) {
	link, user, ok := h.ownedLink(w, r)
	if !ok {
		return
	}

	data := linkRequestsPageData{
		LinkID:   link.ID,
		Alias:    link.AliasString(),
		ShortURL: linkmanager.ShortLinkHost + link.AliasString(),
		ShowIP:   showsRequestIPs(user),

		RetentionDays: linkmanager.RequestRetentionDays,
	}
	if err := h.DB.Model(&models.LinkRequest{}).Where("link_id = ?", link.ID).Count(&data.Total).Error; err != nil {
		log.Printf("account: failed to count requests for link %d: %v", link.ID, err)
		http.Error(w, "failed to load requests", http.StatusInternalServerError)
		return
	}
	if err := h.DB.Where("link_id = ?", link.ID).Order("created_at DESC").Limit(maxRequestsShown).Find(&data.Requests).Error; err != nil {
		log.Printf("account: failed to load requests for link %d: %v", link.ID, err)
		http.Error(w, "failed to load requests", http.StatusInternalServerError)
		return
	}
	data.Shown = len(data.Requests)

	if err := h.Templates.ExecuteTemplate(w, "link_requests.html", data); err != nil {
		log.Printf("template %q error: %v", "link_requests.html", err)
		http.Error(w, "template error", http.StatusInternalServerError)
	}
}

// LinkRequestsDownloadHandler sends every request for a link as an Excel
// workbook. The route deliberately has no .xlsx suffix: Cloudflare caches
// that extension by default.
func (h *Handlers) LinkRequestsDownloadHandler(w http.ResponseWriter, r *http.Request) {
	link, user, ok := h.ownedLink(w, r)
	if !ok {
		return
	}

	fail := func(msg string, err error) {
		log.Printf("account: %s for link %d: %v", msg, link.ID, err)
		http.Error(w, "failed to build the download", http.StatusInternalServerError)
	}

	rows, err := h.DB.Model(&models.LinkRequest{}).Where("link_id = ?", link.ID).Order("created_at DESC").Rows()
	if err != nil {
		fail("failed to load requests", err)
		return
	}
	defer rows.Close()

	book, err := newRequestsWorkbook(showsRequestIPs(user))
	if err != nil {
		fail("failed to start workbook", err)
		return
	}
	defer book.Close()

	for rows.Next() {
		var req models.LinkRequest
		if err := h.DB.ScanRows(rows, &req); err != nil {
			fail("failed to read request", err)
			return
		}
		if err := book.add(req); err != nil {
			fail("failed to add request to workbook", err)
			return
		}
	}
	if err := rows.Err(); err != nil {
		fail("failed to read requests", err)
		return
	}

	w.Header().Set("Content-Type", "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", link.AliasString()+"-requests.xlsx"))
	if err := book.writeTo(w); err != nil {
		log.Printf("account: failed to send workbook for link %d: %v", link.ID, err)
	}
}

const requestsSheet = "Requests"

type requestColumn struct {
	name  string
	width float64
	value func(models.LinkRequest) any
}

// requestColumns lists the workbook's columns after the time column.
func requestColumns(includeIP bool) []requestColumn {
	var cols []requestColumn
	if includeIP {
		cols = append(cols, requestColumn{"IP", 18, func(r models.LinkRequest) any { return r.IP }})
	}
	return append(cols,
		requestColumn{"Location", 24, func(r models.LinkRequest) any { return r.Location }},
		requestColumn{"Method", 9, func(r models.LinkRequest) any { return r.Method }},
		requestColumn{"Path", 40, func(r models.LinkRequest) any { return r.Path }},
		requestColumn{"Status", 8, func(r models.LinkRequest) any { return r.Status }},
		requestColumn{"Referrer", 40, func(r models.LinkRequest) any { return r.Referrer }},
		requestColumn{"User agent", 60, func(r models.LinkRequest) any { return r.UserAgent }},
	)
}

// requestsWorkbook streams request rows into a single-sheet workbook. Every
// visitor-controlled value is written as a plain string cell, so a value like
// "=HYPERLINK(...)" is shown as text and never run as a formula.
type requestsWorkbook struct {
	file      *excelize.File
	sheet     *excelize.StreamWriter
	cols      []requestColumn
	timeStyle int
	row       int
}

func newRequestsWorkbook(includeIP bool) (*requestsWorkbook, error) {
	f := excelize.NewFile()
	b := &requestsWorkbook{file: f, cols: requestColumns(includeIP), row: 1}
	if err := f.SetSheetName("Sheet1", requestsSheet); err != nil {
		f.Close()
		return nil, err
	}

	var err error
	if b.sheet, err = f.NewStreamWriter(requestsSheet); err != nil {
		f.Close()
		return nil, err
	}
	timeFormat := "yyyy-mm-dd hh:mm:ss"
	if b.timeStyle, err = f.NewStyle(&excelize.Style{CustomNumFmt: &timeFormat}); err != nil {
		f.Close()
		return nil, err
	}
	headerStyle, err := f.NewStyle(&excelize.Style{Font: &excelize.Font{Bold: true}})
	if err != nil {
		f.Close()
		return nil, err
	}

	// Column widths and the frozen header row must be set before any rows.
	header := []any{excelize.Cell{StyleID: headerStyle, Value: "Time (UTC)"}}
	if err := b.sheet.SetColWidth(1, 1, 20); err != nil {
		f.Close()
		return nil, err
	}
	for i, col := range b.cols {
		if err := b.sheet.SetColWidth(i+2, i+2, col.width); err != nil {
			f.Close()
			return nil, err
		}
		header = append(header, excelize.Cell{StyleID: headerStyle, Value: col.name})
	}
	if err := b.sheet.SetPanes(&excelize.Panes{Freeze: true, YSplit: 1, TopLeftCell: "A2", ActivePane: "bottomLeft"}); err != nil {
		f.Close()
		return nil, err
	}
	if err := b.sheet.SetRow("A1", header); err != nil {
		f.Close()
		return nil, err
	}
	return b, nil
}

func (b *requestsWorkbook) add(req models.LinkRequest) error {
	b.row++
	cells := []any{excelize.Cell{StyleID: b.timeStyle, Value: req.CreatedAt.UTC()}}
	for _, col := range b.cols {
		cells = append(cells, col.value(req))
	}
	cell, err := excelize.CoordinatesToCellName(1, b.row)
	if err != nil {
		return err
	}
	return b.sheet.SetRow(cell, cells)
}

func (b *requestsWorkbook) writeTo(w io.Writer) error {
	if err := b.sheet.Flush(); err != nil {
		return err
	}
	return b.file.Write(w)
}

// Close removes any temporary files the stream writer created.
func (b *requestsWorkbook) Close() error {
	return b.file.Close()
}
