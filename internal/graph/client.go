package graph

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Base is the Graph API root (a variable so tests can point it to a fake server).
var Base = "https://graph.microsoft.com/v1.0"

type TokenSource interface {
	Token(ctx context.Context) (string, error)
}

type StaticToken string

func (s StaticToken) Token(context.Context) (string, error) { return string(s), nil }

type Client struct {
	http *http.Client
	ts   TokenSource
}

type HTTPError struct {
	Status int
	Body   string
}

func (e *HTTPError) Error() string { return fmt.Sprintf("graph: HTTP %d: %s", e.Status, e.Body) }

func IsStatus(err error, status int) bool {
	var he *HTTPError
	return errors.As(err, &he) && he.Status == status
}

func NewHTTPClient() *http.Client {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.ResponseHeaderTimeout = 90 * time.Second
	tr.MaxIdleConns = 2
	tr.MaxIdleConnsPerHost = 2
	return &http.Client{Transport: tr}
}

func NewClient(h *http.Client, ts TokenSource) *Client { return &Client{http: h, ts: ts} }

func (c *Client) do(ctx context.Context, u string, prefer bool) (*http.Response, error) {
	if strings.HasPrefix(u, "/") {
		u = Base + u
	}
	for attempt := 0; ; attempt++ {
		tok, err := c.ts.Token(ctx)
		if err != nil {
			return nil, err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", "Bearer "+tok)
		if prefer {
			req.Header.Add("Prefer", `IdType="ImmutableId"`)
			req.Header.Add("Prefer", "odata.maxpagesize=50")
		}
		resp, err := c.http.Do(req)
		if err != nil {
			if attempt < 4 && ctx.Err() == nil {
				if sleep(ctx, backoff(attempt)) != nil {
					return nil, ctx.Err()
				}
				continue
			}
			return nil, err
		}
		if resp.StatusCode < 300 {
			return resp, nil
		}
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		resp.Body.Close()
		switch resp.StatusCode {
		case 429, 502, 503, 504:
			if attempt < 6 {
				wait := backoff(attempt)
				if ra, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil && ra > 0 {
					wait = time.Duration(ra) * time.Second
					if wait > 5*time.Minute {
						wait = 5 * time.Minute
					}
				}
				if sleep(ctx, wait) != nil {
					return nil, ctx.Err()
				}
				continue
			}
		}
		return nil, &HTTPError{Status: resp.StatusCode, Body: string(b)}
	}
}

func backoff(attempt int) time.Duration { return time.Duration(2<<attempt) * time.Second }

func sleep(ctx context.Context, d time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}

func (c *Client) getJSON(ctx context.Context, u string, prefer bool, v any) error {
	resp, err := c.do(ctx, u, prefer)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	return json.NewDecoder(resp.Body).Decode(v)
}

// Download streams the raw RFC 822 message into w.
func (c *Client) Download(ctx context.Context, messageID string, w io.Writer) (int64, error) {
	resp, err := c.do(ctx, "/me/messages/"+url.PathEscape(messageID)+"/$value", true)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	return io.Copy(w, resp.Body)
}

func (c *Client) Me(ctx context.Context) (email, name string, err error) {
	var me struct {
		DisplayName       string `json:"displayName"`
		Mail              string `json:"mail"`
		UserPrincipalName string `json:"userPrincipalName"`
	}
	if err = c.getJSON(ctx, "/me?$select=displayName,mail,userPrincipalName", false, &me); err != nil {
		return
	}
	email = me.Mail
	if email == "" {
		email = me.UserPrincipalName
	}
	return email, me.DisplayName, nil
}

type Folder struct {
	ID               string `json:"id"`
	DisplayName      string `json:"displayName"`
	ChildFolderCount int    `json:"childFolderCount"`
}

// WellKnownID resolves a well-known folder name (junkemail, deleteditems, ...) to its ID.
// Returns "" if the folder does not exist.
func (c *Client) WellKnownID(ctx context.Context, name string) (string, error) {
	var f Folder
	err := c.getJSON(ctx, "/me/mailFolders/"+name+"?$select=id", true, &f)
	if IsStatus(err, 404) {
		return "", nil
	}
	return f.ID, err
}

// ListFolders lists direct child folders of parentID (top-level folders if empty).
func (c *Client) ListFolders(ctx context.Context, parentID string) ([]Folder, error) {
	u := "/me/mailFolders"
	if parentID != "" {
		u = "/me/mailFolders/" + url.PathEscape(parentID) + "/childFolders"
	}
	u += "?$top=100&$select=id,displayName,childFolderCount"
	var all []Folder
	for u != "" {
		var page struct {
			Value []Folder `json:"value"`
			Next  string   `json:"@odata.nextLink"`
		}
		if err := c.getJSON(ctx, u, true, &page); err != nil {
			return nil, err
		}
		all = append(all, page.Value...)
		u = page.Next
	}
	return all, nil
}

type DeltaItem struct {
	ID               string `json:"id"`
	ParentFolderID   string `json:"parentFolderId"`
	ReceivedDateTime string `json:"receivedDateTime"`
	Removed          *struct {
		Reason string `json:"reason"`
	} `json:"@removed"`
}

// Delta walks the delta query of a folder and returns the new deltaLink.
func (c *Client) Delta(ctx context.Context, folderID, deltaLink string, fn func(DeltaItem) error) (string, error) {
	u := deltaLink
	if u == "" {
		u = "/me/mailFolders/" + url.PathEscape(folderID) + "/messages/delta?$select=id,parentFolderId,receivedDateTime"
	}
	for {
		var page struct {
			Value []DeltaItem `json:"value"`
			Next  string      `json:"@odata.nextLink"`
			Delta string      `json:"@odata.deltaLink"`
		}
		if err := c.getJSON(ctx, u, true, &page); err != nil {
			return "", err
		}
		for _, it := range page.Value {
			if err := fn(it); err != nil {
				return "", err
			}
		}
		if page.Next != "" {
			u = page.Next
			continue
		}
		if page.Delta == "" {
			return "", errors.New("graph: delta response without deltaLink")
		}
		return page.Delta, nil
	}
}

// MessageParent returns the folder ID a message currently lives in.
// An empty string means the message no longer exists.
func (c *Client) MessageParent(ctx context.Context, messageID string) (string, error) {
	var m struct {
		ParentFolderID string `json:"parentFolderId"`
	}
	err := c.getJSON(ctx, "/me/messages/"+url.PathEscape(messageID)+"?$select=parentFolderId", true, &m)
	if IsStatus(err, 404) {
		return "", nil
	}
	return m.ParentFolderID, err
}
