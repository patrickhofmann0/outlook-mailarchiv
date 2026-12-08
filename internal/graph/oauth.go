package graph

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const Scope = "Mail.Read offline_access User.Read"

type OAuth struct {
	ClientID  string
	Authority string
	HTTP      *http.Client
}

type DeviceCode struct {
	DeviceCode      string `json:"device_code"`
	UserCode        string `json:"user_code"`
	VerificationURI string `json:"verification_uri"`
	ExpiresIn       int    `json:"expires_in"`
	Interval        int    `json:"interval"`
	Message         string `json:"message"`
}

type Token struct {
	AccessToken  string
	RefreshToken string
	Expires      time.Time
}

type OAuthError struct {
	Code string `json:"error"`
	Desc string `json:"error_description"`
}

func (e *OAuthError) Error() string {
	d := e.Desc
	if i := strings.IndexByte(d, '\n'); i > 0 {
		d = d[:i]
	}
	return e.Code + ": " + d
}

func (o *OAuth) endpoint(name string) string {
	return "https://login.microsoftonline.com/" + o.Authority + "/oauth2/v2.0/" + name
}

func (o *OAuth) post(ctx context.Context, endpoint string, form url.Values, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := o.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode >= 400 {
		var oe OAuthError
		if json.Unmarshal(body, &oe) == nil && oe.Code != "" {
			return &oe
		}
		return fmt.Errorf("oauth: HTTP %d", resp.StatusCode)
	}
	return json.Unmarshal(body, out)
}

func (o *OAuth) StartDeviceCode(ctx context.Context) (*DeviceCode, error) {
	var dc DeviceCode
	err := o.post(ctx, o.endpoint("devicecode"), url.Values{
		"client_id": {o.ClientID},
		"scope":     {Scope},
	}, &dc)
	if err != nil {
		return nil, err
	}
	if dc.Interval < 1 {
		dc.Interval = 5
	}
	return &dc, nil
}

type tokenResp struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	ExpiresIn    int    `json:"expires_in"`
}

func (t tokenResp) token() *Token {
	return &Token{
		AccessToken:  t.AccessToken,
		RefreshToken: t.RefreshToken,
		Expires:      time.Now().Add(time.Duration(t.ExpiresIn) * time.Second),
	}
}

// PollDeviceCode blocks until the user confirmed the code, it expired or ctx ends.
func (o *OAuth) PollDeviceCode(ctx context.Context, dc *DeviceCode) (*Token, error) {
	interval := time.Duration(dc.Interval) * time.Second
	deadline := time.Now().Add(time.Duration(dc.ExpiresIn) * time.Second)
	for {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(interval):
		}
		if time.Now().After(deadline) {
			return nil, fmt.Errorf("Der Code ist abgelaufen")
		}
		var tr tokenResp
		err := o.post(ctx, o.endpoint("token"), url.Values{
			"grant_type":  {"urn:ietf:params:oauth:grant-type:device_code"},
			"client_id":   {o.ClientID},
			"device_code": {dc.DeviceCode},
		}, &tr)
		if err == nil {
			return tr.token(), nil
		}
		oe, ok := err.(*OAuthError)
		if !ok {
			continue
		}
		switch oe.Code {
		case "authorization_pending":
		case "slow_down":
			interval += 5 * time.Second
		case "authorization_declined":
			return nil, fmt.Errorf("Die Anmeldung wurde abgelehnt")
		case "expired_token", "bad_verification_code":
			return nil, fmt.Errorf("Der Code ist abgelaufen")
		default:
			return nil, oe
		}
	}
}

func (o *OAuth) Refresh(ctx context.Context, refresh string) (*Token, error) {
	var tr tokenResp
	err := o.post(ctx, o.endpoint("token"), url.Values{
		"grant_type":    {"refresh_token"},
		"client_id":     {o.ClientID},
		"refresh_token": {refresh},
		"scope":         {Scope},
	}, &tr)
	if err != nil {
		return nil, err
	}
	t := tr.token()
	if t.RefreshToken == "" {
		t.RefreshToken = refresh
	}
	return t, nil
}
