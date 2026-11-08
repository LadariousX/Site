package handlers

import (
	"log"
	"net"
	"net/http"
	"strings"
	"time"

	"site/link-manager/models"
)

// maxRequestFieldBytes caps client-controlled values so a single request
// can't store an arbitrarily large row.
const maxRequestFieldBytes = 512

// statusRecorder remembers the status code a handler responded with.
type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (s *statusRecorder) WriteHeader(code int) {
	if s.status == 0 {
		s.status = code
	}
	s.ResponseWriter.WriteHeader(code)
}

func (s *statusRecorder) Write(b []byte) (int, error) {
	if s.status == 0 {
		s.status = http.StatusOK
	}
	return s.ResponseWriter.Write(b)
}

func (s *statusRecorder) Unwrap() http.ResponseWriter { return s.ResponseWriter }

// TrackRequests records each request to a /l/{alias} route after next has
// handled it. A failure to record is logged and never affects the visitor.
func (h *Handlers) TrackRequests(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w}
		next(rec, r)
		if rec.status == 0 {
			rec.status = http.StatusOK
		}
		h.recordRequest(r, rec.status, start)
	}
}

func (h *Handlers) recordRequest(r *http.Request, status int, at time.Time) {
	// The inner join skips anonymous links: nobody can view their requests, so
	// they aren't collected.
	var link struct {
		ID         uint
		OwnerEmail string
	}
	result := h.DB.Table("links").
		Select("links.id, users.email AS owner_email").
		Joins("JOIN users ON users.id = links.user_id").
		Where("links.alias = ? AND links.deleted_at IS NULL", r.PathValue("alias")).
		Limit(1).
		Scan(&link)
	if result.Error != nil {
		log.Printf("link-manager: failed to look up link for request log: %v", result.Error)
		return
	}
	if result.RowsAffected == 0 {
		return
	}

	err := h.DB.Create(&models.LinkRequest{
		CreatedAt: at,
		LinkID:    link.ID,
		IP:        requestField(storedIP(r, link.OwnerEmail)),
		Location:  requestField(visitorLocation(r)),
		Method:    requestField(r.Method),
		Path:      requestField(r.URL.Path),
		Status:    status,
		Referrer:  requestField(r.Referer()),
		UserAgent: requestField(r.UserAgent()),
	}).Error
	if err != nil {
		log.Printf("link-manager: failed to record request for link %d: %v", link.ID, err)
	}
}

// storedIP returns the address to log for a visit: visitor IPs are only kept
// for links owned by the site owner, never for other accounts' links.
func storedIP(r *http.Request, linkOwnerEmail string) string {
	if linkOwnerEmail != ownerEmail {
		return ""
	}
	return clientIP(r)
}

// clientIP returns the visitor's address. Production traffic can only arrive
// through the Cloudflare tunnel, which sets CF-Connecting-IP; nginx's
// X-Real-IP there is just the tunnel container, so it's only a fallback for
// requests that didn't come through Cloudflare.
func clientIP(r *http.Request) string {
	if ip := r.Header.Get("CF-Connecting-IP"); ip != "" {
		return ip
	}
	if ip := r.Header.Get("X-Real-IP"); ip != "" {
		return ip
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// visitorLocation joins whichever Cloudflare location headers are present.
// CF-IPCountry comes from IP geolocation; city and region also need the "Add
// visitor location headers" managed transform enabled in Cloudflare.
func visitorLocation(r *http.Request) string {
	var parts []string
	for _, header := range []string{"CF-IPCity", "CF-Region", "CF-IPCountry"} {
		if v := r.Header.Get(header); v != "" {
			parts = append(parts, v)
		}
	}
	return strings.Join(parts, ", ")
}

// requestField truncates a value and makes it storable: Postgres text rejects
// invalid UTF-8 and NUL bytes, both of which a visitor can send (e.g. %00 in
// a URL path).
func requestField(s string) string {
	if len(s) > maxRequestFieldBytes {
		s = s[:maxRequestFieldBytes]
	}
	return strings.ReplaceAll(strings.ToValidUTF8(s, ""), "\x00", "")
}
