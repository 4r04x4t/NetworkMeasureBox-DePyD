//go:build !router

package server

import (
	"bytes"
	"compress/gzip"
	"net/http"
	"strconv"
	"strings"
)

// Document is an answer that is a whole file rather than JSON (the SLA dossier and its CSV
// files, package R-03b): the bytes are made in full before anything is sent, so a failed render
// sends nothing (brief R-03 4.16). Only the types below are allowed.
type Document struct {
	Type     string // one of the Doc types below
	FileName string // the download name: [A-Za-z0-9._-] only, else no name is given
	Inline   bool   // shown in the browser (the dossier); false: saved
	Bytes    []byte
}

// The document types.
const (
	DocHTML = "text/html; charset=utf-8"
	DocCSV  = "text/csv; charset=utf-8"
	// DocCSS is a style sheet the box wrote itself from checked values (package P-09s: the
	// chosen theme's colour tokens); never a byte of an uploaded file.
	DocCSS = "text/css; charset=utf-8"
	// DocPCAP is a packet capture file the box's capture helper wrote (package G7b); saved only.
	DocPCAP = "application/vnd.tcpdump.pcap"
	// DocGzip is a gzip-compressed tar bundle written by the box; saved only, never double-compressed.
	DocGzip = "application/gzip"
	// DocText is plain text or NDJSON log content written by the box.
	DocText = "text/plain; charset=utf-8"
)

// cspDocument is the dossier's policy: no script, no request of any kind; its own inline style
// and inline SVG only.
const cspDocument = "default-src 'none'; style-src 'unsafe-inline'; img-src data:; frame-ancestors 'none'; " +
	"base-uri 'none'; form-action 'none'"

func safeFileName(n string) bool {
	if n == "" || len(n) > 128 || strings.HasPrefix(n, ".") {
		return false
	}
	for _, c := range n {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '.' || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

func allowedDocType(t string) bool {
	return t == DocHTML || t == DocCSV || t == DocCSS || t == DocPCAP || t == DocGzip || t == DocText
}

func writeDocument(x *exchange, d Document) {
	if !allowedDocType(d.Type) {
		x.fail(errCode(CodeInternal, "the answer could not be encoded"))
		return
	}
	h := x.w.Header()
	h.Set("Content-Type", d.Type)
	h.Set("Cache-Control", cacheNever)
	h.Set("Content-Security-Policy", cspDocument)
	h.Set("Vary", "Accept-Encoding")
	disp := "attachment"
	if d.Inline && d.Type != DocPCAP && d.Type != DocGzip {
		disp = "inline"
	}
	if safeFileName(d.FileName) {
		disp += `; filename="` + d.FileName + `"`
	}
	if d.Type != DocCSS {
		h.Set("Content-Disposition", disp)
	}
	body := d.Bytes
	if d.Type != DocGzip && len(body) > gzipFrom && acceptsGzip(x.r) {
		var buf bytes.Buffer
		zw := gzip.NewWriter(&buf)
		_, _ = zw.Write(body)
		if zw.Close() == nil {
			body = buf.Bytes()
			h.Set("Content-Encoding", "gzip")
		}
	}
	h.Set("Content-Length", strconv.Itoa(len(body)))
	x.w.WriteHeader(http.StatusOK)
	_, _ = x.w.Write(body)
}
