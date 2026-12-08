package mailparse

import (
	"io"
	"strings"
	"testing"
)

const sample = "From: =?UTF-8?Q?J=C3=BCrgen_M=C3=BCller?= <j@example.com>\r\n" +
	"To: a@example.com, \"B\" <b@example.com>\r\n" +
	"Subject: =?ISO-8859-1?Q?Rechnung_f=FCr_M=E4rz?=\r\n" +
	"Date: Mon, 02 Jan 2023 15:04:05 +0100\r\n" +
	"MIME-Version: 1.0\r\n" +
	"Content-Type: multipart/mixed; boundary=XX\r\n\r\n" +
	"--XX\r\nContent-Type: multipart/alternative; boundary=YY\r\n\r\n" +
	"--YY\r\nContent-Type: text/html; charset=utf-8\r\nContent-Transfer-Encoding: quoted-printable\r\n\r\n" +
	"<html><head><style>p{}</style></head><body><p>Hallo =C3=A4 Welt</p><img src=3D\"cid:img1\"></body></html>\r\n" +
	"--YY--\r\n" +
	"--XX\r\nContent-Type: application/pdf; name=\"rechnung.pdf\"\r\nContent-Disposition: attachment; filename=\"rechnung.pdf\"\r\nContent-Transfer-Encoding: base64\r\n\r\n" +
	"SGVsbG8gUERG\r\n" +
	"--XX\r\nContent-Type: image/png\r\nContent-ID: <img1>\r\nContent-Transfer-Encoding: base64\r\n\r\niVBORw0K\r\n" +
	"--XX--\r\n"

func TestParse(t *testing.T) {
	m, err := Parse(strings.NewReader(sample), Options{CollectInline: true})
	if err != nil {
		t.Fatal(err)
	}
	if m.Subject != "Rechnung für März" || m.FromName != "Jürgen Müller" || m.FromAddr != "j@example.com" {
		t.Errorf("headers: %+v", m)
	}
	if !strings.Contains(m.Text, "Hallo ä Welt") || strings.Contains(m.Text, "p{}") {
		t.Errorf("text: %q", m.Text)
	}
	if len(m.Attachments) != 2 || m.Attachments[0].Name != "rechnung.pdf" || m.Attachments[0].Size != 9 {
		t.Errorf("attachments: %+v", m.Attachments)
	}
	if m.Attachments[1].ContentID != "img1" || m.Attachments[1].Data == nil {
		t.Errorf("inline: %+v", m.Attachments[1])
	}
	if m.Date.IsZero() {
		t.Error("date")
	}
}

func TestOpenAttachment(t *testing.T) {
	var got string
	err := OpenAttachment(strings.NewReader(sample), 0, func(a Attachment, r io.Reader) error {
		b, _ := io.ReadAll(r)
		got = string(b)
		return nil
	})
	if err != nil || got != "Hello PDF" {
		t.Fatalf("got %q err %v", got, err)
	}
	if err := OpenAttachment(strings.NewReader(sample), 5, func(Attachment, io.Reader) error { return nil }); err != ErrAttachmentNotFound {
		t.Errorf("want not found, got %v", err)
	}
}
