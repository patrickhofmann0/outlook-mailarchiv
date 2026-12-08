package mailparse

import (
	"bufio"
	"encoding/base64"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net/mail"
	"net/textproto"
	"strconv"
	"strings"
	"time"

	"golang.org/x/text/encoding/htmlindex"
)

type Attachment struct {
	Index       int    `json:"index"`
	Name        string `json:"name"`
	ContentType string `json:"content_type"`
	ContentID   string `json:"-"`
	Size        int64  `json:"size"`
	Inline      bool   `json:"inline"`
	Data        []byte `json:"-"`
}

type Message struct {
	Subject     string
	FromName    string
	FromAddr    string
	To          string
	Cc          string
	Date        time.Time
	Text        string
	HTML        string
	Attachments []Attachment
}

type Options struct {
	MaxText       int  // max bytes of text/html kept (default 1 MiB)
	CollectInline bool // keep small cid images in Attachment.Data
}

var ErrAttachmentNotFound = errors.New("attachment not found")

const (
	maxDepth        = 12
	maxInlineImage  = 1 << 20
	maxInlineTotal  = 4 << 20
	defaultMaxBytes = 1 << 20
)

var wordDec = &mime.WordDecoder{CharsetReader: charsetReader}

func charsetReader(cs string, r io.Reader) (io.Reader, error) {
	return toUTF8(r, cs), nil
}

func toUTF8(r io.Reader, charset string) io.Reader {
	cs := strings.ToLower(strings.TrimSpace(charset))
	if cs == "" || cs == "utf-8" || cs == "utf8" || cs == "us-ascii" {
		return r
	}
	enc, err := htmlindex.Get(cs)
	if err != nil || enc == nil {
		return r
	}
	return enc.NewDecoder().Reader(r)
}

func decodeHeader(s string) string {
	d, err := wordDec.DecodeHeader(s)
	if err != nil {
		d = s
	}
	return strings.ToValidUTF8(strings.TrimSpace(d), "")
}

func formatAddrs(raw string) string {
	if strings.TrimSpace(raw) == "" {
		return ""
	}
	p := &mail.AddressParser{WordDecoder: wordDec}
	list, err := p.ParseList(raw)
	if err != nil {
		return decodeHeader(raw)
	}
	parts := make([]string, 0, len(list))
	for _, a := range list {
		if a.Name != "" {
			parts = append(parts, a.Name+" <"+a.Address+">")
		} else {
			parts = append(parts, a.Address)
		}
	}
	return strings.ToValidUTF8(strings.Join(parts, ", "), "")
}

type b64Filter struct{ r io.Reader }

func (f b64Filter) Read(p []byte) (int, error) {
	for {
		n, err := f.r.Read(p)
		j := 0
		for i := 0; i < n; i++ {
			switch p[i] {
			case ' ', '\t', '\r', '\n', '=':
			default:
				p[j] = p[i]
				j++
			}
		}
		if j > 0 || err != nil {
			return j, err
		}
	}
}

func decodedBody(h textproto.MIMEHeader, r io.Reader) io.Reader {
	switch strings.ToLower(strings.TrimSpace(h.Get("Content-Transfer-Encoding"))) {
	case "base64":
		return base64.NewDecoder(base64.RawStdEncoding, b64Filter{r})
	case "quoted-printable":
		return quotedprintable.NewReader(r)
	}
	return r
}

type partInfo struct {
	mediaType  string
	params     map[string]string
	name       string
	attachment bool
	inline     bool
	contentID  string
}

func classify(h textproto.MIMEHeader) partInfo {
	var pi partInfo
	ct := h.Get("Content-Type")
	if strings.TrimSpace(ct) == "" {
		pi.mediaType, pi.params = "text/plain", map[string]string{}
	} else if mt, params, err := mime.ParseMediaType(ct); err == nil {
		pi.mediaType, pi.params = mt, params
	} else {
		pi.mediaType = strings.ToLower(strings.TrimSpace(strings.SplitN(ct, ";", 2)[0]))
		pi.params = map[string]string{}
	}
	disp, dparams, _ := mime.ParseMediaType(h.Get("Content-Disposition"))
	name := dparams["filename"]
	if name == "" {
		name = pi.params["name"]
	}
	pi.name = decodeHeader(name)
	isText := pi.mediaType == "text/plain" || pi.mediaType == "text/html"
	pi.attachment = disp == "attachment" || pi.name != "" || !isText
	pi.contentID = strings.Trim(strings.TrimSpace(h.Get("Content-Id")), "<>")
	pi.inline = pi.contentID != "" || disp == "inline"
	return pi
}

type leafFn func(h textproto.MIMEHeader, pi partInfo, body io.Reader) (stop bool, err error)

func walk(h textproto.MIMEHeader, body io.Reader, depth int, fn leafFn) (bool, error) {
	pi := classify(h)
	if strings.HasPrefix(pi.mediaType, "multipart/") && pi.params["boundary"] != "" && depth < maxDepth {
		mr := multipart.NewReader(body, pi.params["boundary"])
		for {
			p, err := mr.NextRawPart()
			if err != nil {
				return false, nil
			}
			stop, err := walk(p.Header, p, depth+1, fn)
			if stop || err != nil {
				return stop, err
			}
		}
	}
	return fn(h, pi, body)
}

func readText(h textproto.MIMEHeader, pi partInfo, body io.Reader, max int) string {
	r := toUTF8(decodedBody(h, body), pi.params["charset"])
	b, _ := io.ReadAll(io.LimitReader(r, int64(max)))
	return strings.ToValidUTF8(string(b), "")
}

func openMessage(r io.Reader) (*mail.Message, error) {
	return mail.ReadMessage(bufio.NewReaderSize(r, 32<<10))
}

func Parse(r io.Reader, o Options) (*Message, error) {
	if o.MaxText <= 0 {
		o.MaxText = defaultMaxBytes
	}
	msg, err := openMessage(r)
	if err != nil {
		return nil, err
	}
	hd := msg.Header
	m := &Message{
		Subject: decodeHeader(hd.Get("Subject")),
		To:      formatAddrs(hd.Get("To")),
		Cc:      formatAddrs(hd.Get("Cc")),
	}
	if raw := hd.Get("From"); raw != "" {
		p := &mail.AddressParser{WordDecoder: wordDec}
		if a, err := p.Parse(raw); err == nil {
			m.FromName, m.FromAddr = strings.ToValidUTF8(a.Name, ""), a.Address
		} else {
			m.FromName = decodeHeader(raw)
		}
	}
	if d, err := mail.ParseDate(hd.Get("Date")); err == nil {
		m.Date = d
	}

	var plain, htmlBody strings.Builder
	idx, inlineTotal := 0, 0
	_, _ = walk(textproto.MIMEHeader(hd), msg.Body, 0, func(h textproto.MIMEHeader, pi partInfo, body io.Reader) (bool, error) {
		if !pi.attachment {
			sb := &plain
			if pi.mediaType == "text/html" {
				sb = &htmlBody
			}
			if sb.Len() < o.MaxText {
				if sb.Len() > 0 {
					sb.WriteString("\n\n")
				}
				sb.WriteString(readText(h, pi, body, o.MaxText-sb.Len()))
			}
			return false, nil
		}
		a := Attachment{Index: idx, Name: pi.name, ContentType: pi.mediaType, ContentID: pi.contentID, Inline: pi.inline}
		if a.Name == "" {
			a.Name = "anhang-" + strconv.Itoa(idx+1)
		}
		rd := decodedBody(h, body)
		if o.CollectInline && pi.contentID != "" && strings.HasPrefix(pi.mediaType, "image/") && inlineTotal < maxInlineTotal {
			buf, _ := io.ReadAll(io.LimitReader(rd, maxInlineImage+1))
			a.Size = int64(len(buf))
			if len(buf) <= maxInlineImage {
				a.Data = buf
				inlineTotal += len(buf)
			}
			n, _ := io.Copy(io.Discard, rd)
			a.Size += n
		} else {
			a.Size, _ = io.Copy(io.Discard, rd)
		}
		m.Attachments = append(m.Attachments, a)
		idx++
		return false, nil
	})

	m.Text = plain.String()
	m.HTML = htmlBody.String()
	if strings.TrimSpace(m.Text) == "" && m.HTML != "" {
		m.Text = HTMLToText(m.HTML, o.MaxText)
	}
	return m, nil
}

// OpenAttachment locates the attachment with the given index and hands its decoded body to fn.
func OpenAttachment(r io.Reader, index int, fn func(a Attachment, body io.Reader) error) error {
	msg, err := openMessage(r)
	if err != nil {
		return err
	}
	idx := 0
	found := false
	_, err = walk(textproto.MIMEHeader(msg.Header), msg.Body, 0, func(h textproto.MIMEHeader, pi partInfo, body io.Reader) (bool, error) {
		if !pi.attachment {
			return false, nil
		}
		if idx != index {
			idx++
			return false, nil
		}
		found = true
		a := Attachment{Index: idx, Name: pi.name, ContentType: pi.mediaType, Inline: pi.inline}
		if a.Name == "" {
			a.Name = "anhang-" + strconv.Itoa(idx+1)
		}
		return true, fn(a, decodedBody(h, body))
	})
	if err != nil {
		return err
	}
	if !found {
		return ErrAttachmentNotFound
	}
	return nil
}
