// Package threadindex groups the mail of one Exchange conversation for clients that
// thread by References (ADR-0022 of the fork owner).
//
// Exchange and Outlook give every message a Thread-Index: 22 bytes that name the
// conversation (a reserved byte, a FILETIME and a GUID), and five more bytes per reply.
// A client that threads by References cannot use it, and a reply whose parent never
// reached the mailbox (the user was added to the conversation later) stays alone. Root
// adds a stand-in Message-ID made of those 22 bytes as the first entry of References,
// so every message of the conversation names the same start, which clients such as
// plMail group even when that start is missing (the JWZ empty container).
package threadindex

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"strings"

	"easbridge/internal/mimeutil"
)

// Domain is the domain of the stand-in Message-IDs; .invalid never resolves (RFC 6761).
const Domain = "thread.easbridge.invalid"

// rootLen is the length of the conversation part of a Thread-Index.
const rootLen = 22

// RootID is the stand-in Message-ID (without brackets) of the conversation a
// Thread-Index value names, "" when the value is not a Thread-Index.
func RootID(threadIndex string) string {
	v := strings.Join(strings.Fields(threadIndex), "")
	raw, err := base64.StdEncoding.DecodeString(v)
	if err != nil {
		raw, err = base64.RawStdEncoding.DecodeString(strings.TrimRight(v, "="))
	}
	if err != nil || len(raw) < rootLen || (len(raw)-rootLen)%5 != 0 {
		return ""
	}
	sum := sha256.Sum256(raw[:rootLen])
	return "conv-" + hex.EncodeToString(sum[:16]) + "@" + Domain
}

// field is one header field: its name and every raw line, continuation lines included.
type field struct {
	name  string
	lines []string
}

func (f field) value() string {
	var b strings.Builder
	for i, l := range f.lines {
		if i == 0 {
			if _, v, ok := strings.Cut(l, ":"); ok {
				b.WriteString(v)
			}
			continue
		}
		b.WriteString(l)
	}
	return strings.TrimSpace(strings.NewReplacer("\r", "", "\n", "").Replace(b.String()))
}

// Root returns the message with the stand-in root first in References, and whether it
// changed anything. A message without a usable Thread-Index, one signed with DKIM (a
// header change could break the signature), one that already names the root first, or
// one whose header cannot be read is returned as it is.
func Root(mime []byte) ([]byte, bool) {
	hdr, body := mimeutil.SplitHeader(mime)
	// Only a header that ends with its blank line: anything else is not a message
	// this package can rewrite safely.
	if !bytes.HasSuffix(hdr, []byte("\n\n")) && !bytes.HasSuffix(hdr, []byte("\r\n\r\n")) {
		return mime, false
	}
	eol := "\n"
	if bytes.Contains(hdr, []byte("\r\n")) {
		eol = "\r\n"
	}
	text := strings.TrimRight(string(hdr), "\r\n")
	var fields []field
	for _, l := range strings.SplitAfter(text, "\n") {
		if l == "" {
			continue
		}
		if (l[0] == ' ' || l[0] == '\t') && len(fields) > 0 {
			fields[len(fields)-1].lines = append(fields[len(fields)-1].lines, l)
			continue
		}
		name, _, ok := strings.Cut(l, ":")
		if !ok {
			return mime, false
		}
		fields = append(fields, field{name: strings.ToLower(strings.TrimSpace(name)), lines: []string{l}})
	}
	var threadIndex string
	refs, irt := -1, -1
	for i, f := range fields {
		switch f.name {
		case "dkim-signature":
			return mime, false
		case "thread-index":
			if threadIndex == "" {
				threadIndex = f.value()
			}
		case "references":
			if refs < 0 {
				refs = i
			}
		case "in-reply-to":
			if irt < 0 {
				irt = i
			}
		}
	}
	root := RootID(threadIndex)
	if root == "" {
		return mime, false
	}
	id := "<" + root + ">"
	var rest string
	switch {
	case refs >= 0:
		rest = fields[refs].value()
	case irt >= 0:
		rest = fields[irt].value()
	}
	if strings.HasPrefix(rest, id) {
		return mime, false
	}
	rest = strings.TrimSpace(strings.ReplaceAll(rest, id, ""))
	nf := field{name: "references", lines: []string{"References: " + id}}
	if rest != "" {
		nf.lines = append(nf.lines, " "+rest)
	}
	// One line per entry: the line stays short, and the order is kept.
	var lines []string
	for i, l := range nf.lines {
		if i == 0 {
			lines = append(lines, l)
			continue
		}
		for _, tok := range strings.Fields(l) {
			lines = append(lines, " "+tok)
		}
	}
	nf.lines = lines
	var out strings.Builder
	written := false
	writeNew := func() {
		out.WriteString(strings.Join(nf.lines, eol))
		out.WriteString(eol)
		written = true
	}
	for i, f := range fields {
		if i == refs {
			writeNew()
			continue
		}
		for _, l := range f.lines {
			out.WriteString(strings.TrimRight(l, "\r\n"))
			out.WriteString(eol)
		}
	}
	if !written {
		writeNew()
	}
	out.WriteString(eol)
	res := make([]byte, 0, out.Len()+len(body))
	res = append(res, out.String()...)
	res = append(res, body...)
	return res, true
}
