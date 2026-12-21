// Package syncclient is the client side of the sync protocol: the HTTP
// client, device sign-in, credential storage, and the push/pull engine
// that moves sealed records between the local index and the server.
package syncclient

import (
	"bufio"
	"bytes"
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

	"github.com/banjo/histori/internal/brand"
	"github.com/banjo/histori/internal/protocol"
)

// Client speaks the sync protocol to one server.
type Client struct {
	// BaseURL is the server, e.g. https://histori.example.com.
	BaseURL string
	// Token is the device token sent as a bearer token.
	Token string
	// HTTP is the client to use; one with sane timeouts when nil.
	HTTP *http.Client
	// UserAgent is sent with every request.
	UserAgent string
}

// APIError is an error response from the server.
type APIError struct {
	Status int
	Body   protocol.Error
}

func (e *APIError) Error() string {
	return fmt.Sprintf("server: %s (%d %s)", e.Body.Message, e.Status, e.Body.Code)
}

// IsCode reports whether err is an APIError with the given code.
func IsCode(err error, code string) bool {
	var ae *APIError
	return errors.As(err, &ae) && ae.Body.Code == code
}

func apiError(err error) *APIError {
	var ae *APIError
	if errors.As(err, &ae) {
		return ae
	}
	return nil
}

var defaultHTTP = &http.Client{Transport: &http.Transport{
	Proxy:                 http.ProxyFromEnvironment,
	ResponseHeaderTimeout: 2 * time.Minute,
	IdleConnTimeout:       90 * time.Second,
	TLSHandshakeTimeout:   15 * time.Second,
}}

func (c *Client) http() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return defaultHTTP
}

// NormalizeURL checks a server URL and drops a trailing slash.
func NormalizeURL(s string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(s))
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return "", fmt.Errorf("bad server URL %q: want https://host", s)
	}
	return strings.TrimRight(u.Scheme+"://"+u.Host+u.Path, "/"), nil
}

// do sends a request and returns a 2xx response; any other status is an
// *APIError.
func (c *Client) do(ctx context.Context, method, path string, hdr http.Header, body []byte) (*http.Response, error) {
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(c.BaseURL, "/")+path, rd)
	if err != nil {
		return nil, err
	}
	for k, v := range hdr {
		req.Header[k] = v
	}
	req.Header.Set(protocol.HeaderProtocol, strconv.Itoa(protocol.Version))
	req.Header.Set(brand.ClientHeader, "cli")
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	if c.UserAgent != "" {
		req.Header.Set("User-Agent", c.UserAgent)
	}
	res, err := c.http().Do(req)
	if err != nil {
		return nil, err
	}
	if res.StatusCode/100 == 2 {
		return res, nil
	}
	defer res.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	ae := &APIError{Status: res.StatusCode}
	if json.Unmarshal(data, &ae.Body) != nil || ae.Body.Code == "" {
		ae.Body.Code = "http_" + strconv.Itoa(res.StatusCode)
		ae.Body.Message = strings.TrimSpace(string(data))
		if ae.Body.Message == "" {
			ae.Body.Message = res.Status
		}
	}
	return nil, ae
}

func (c *Client) json(ctx context.Context, method, path string, in, out any) error {
	hdr := http.Header{}
	var body []byte
	if in != nil {
		var err error
		if body, err = json.Marshal(in); err != nil {
			return err
		}
		hdr.Set("Content-Type", "application/json")
	}
	res, err := c.do(ctx, method, path, hdr, body)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if out == nil || res.StatusCode == http.StatusNoContent {
		_, _ = io.Copy(io.Discard, res.Body)
		return nil
	}
	if err := json.NewDecoder(res.Body).Decode(out); err != nil {
		return fmt.Errorf("sync: decode %s %s: %w", method, path, err)
	}
	return nil
}

// --- sign-in ----------------------------------------------------------

// StartDeviceAuth asks the server for a device code (histori login).
func (c *Client) StartDeviceAuth(ctx context.Context, device string) (protocol.DeviceAuthorization, error) {
	var out protocol.DeviceAuthorization
	err := c.json(ctx, "POST", "/v1/auth/device", protocol.DeviceAuthRequest{Device: device}, &out)
	return out, err
}

// ErrDenied and ErrExpiredAuth end PollDeviceToken.
var (
	ErrDenied      = errors.New("the sign-in was denied in the browser")
	ErrExpiredAuth = errors.New("the sign-in request expired; run " + brand.Name + " login again")
)

// PollDeviceToken polls for the token of a device code until the user
// approves it, honouring interval and slow_down. sleep waits between
// polls; nil uses a timer.
func (c *Client) PollDeviceToken(ctx context.Context, da protocol.DeviceAuthorization, sleep func(context.Context, time.Duration) error) (protocol.TokenResponse, error) {
	if sleep == nil {
		sleep = sleepCtx
	}
	interval := time.Duration(max(da.Interval, 1)) * time.Second
	deadline := time.Now().Add(time.Duration(da.ExpiresIn) * time.Second)
	for {
		if err := sleep(ctx, interval); err != nil {
			return protocol.TokenResponse{}, err
		}
		var res protocol.TokenResponse
		err := c.json(ctx, "POST", "/v1/auth/token", protocol.TokenRequest{GrantType: protocol.GrantDeviceCode, DeviceCode: da.DeviceCode}, &res)
		if err == nil {
			return res, nil
		}
		ae := apiError(err)
		if ae == nil {
			if da.ExpiresIn > 0 && time.Now().After(deadline) {
				return protocol.TokenResponse{}, ErrExpiredAuth
			}
			continue
		}
		switch ae.Body.Code {
		case protocol.CodeAuthorizationPending:
		case protocol.CodeSlowDown:
			interval = time.Duration(max(ae.Body.Interval, int(interval.Seconds())+5)) * time.Second
		case protocol.CodeAccessDenied:
			return protocol.TokenResponse{}, ErrDenied
		case protocol.CodeExpiredToken:
			return protocol.TokenResponse{}, ErrExpiredAuth
		default:
			return protocol.TokenResponse{}, err
		}
	}
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// Devices lists the account's signed-in devices.
func (c *Client) Devices(ctx context.Context) ([]protocol.Device, error) {
	var out protocol.DeviceList
	err := c.json(ctx, "GET", "/v1/devices", nil, &out)
	return out.Devices, err
}

// DescribeDevice sets the description of a device by id; id 0 is the
// client's own device. An empty description clears it.
func (c *Client) DescribeDevice(ctx context.Context, id int64, description string) error {
	path := "/v1/devices/current"
	if id != 0 {
		path = "/v1/devices/" + strconv.FormatInt(id, 10)
	}
	return c.json(ctx, "PATCH", path, protocol.DeviceUpdate{Description: description}, nil)
}

// RevokeSelf revokes the client's own token (sign out).
func (c *Client) RevokeSelf(ctx context.Context) error {
	return c.json(ctx, "DELETE", "/v1/devices/current", nil, nil)
}

// --- records ----------------------------------------------------------

// Push sends sealed records.
func (c *Client) Push(ctx context.Context, recs []protocol.Record) (protocol.PushResponse, error) {
	var out protocol.PushResponse
	err := c.json(ctx, "POST", "/v1/records", protocol.PushRequest{Records: recs}, &out)
	return out, err
}

// Pull fetches records after since.
func (c *Client) Pull(ctx context.Context, since int64, limit int) (protocol.PullResponse, error) {
	var out protocol.PullResponse
	err := c.json(ctx, "GET", "/v1/records?since="+strconv.FormatInt(since, 10)+"&limit="+strconv.Itoa(limit), nil, &out)
	return out, err
}

// Hosts returns every host's push resume point.
func (c *Client) Hosts(ctx context.Context) ([]protocol.HostInfo, error) {
	var out protocol.HostsResponse
	err := c.json(ctx, "GET", "/v1/hosts", nil, &out)
	return out.Hosts, err
}

// DeleteKeyVersionsBelow drops records sealed under older keys.
func (c *Client) DeleteKeyVersionsBelow(ctx context.Context, version int) error {
	return c.json(ctx, "DELETE", "/v1/records?key_version_lt="+strconv.Itoa(version), nil, nil)
}

// Keys returns the account's key checks.
func (c *Client) Keys(ctx context.Context) (protocol.KeysResponse, error) {
	var out protocol.KeysResponse
	err := c.json(ctx, "GET", "/v1/keys", nil, &out)
	return out, err
}

// PutKey stores the check of a new key version.
func (c *Client) PutKey(ctx context.Context, k protocol.KeyCheck) error {
	return c.json(ctx, "PUT", "/v1/keys", protocol.PutKeyRequest{KeyCheck: k}, nil)
}

// CreatePairing offers the wrapped account key under a pairing id.
func (c *Client) CreatePairing(ctx context.Context, req protocol.PairingRequest) (protocol.PairingResponse, error) {
	var out protocol.PairingResponse
	err := c.json(ctx, "POST", "/v1/pairing", req, &out)
	return out, err
}

// ClaimPairing takes (and so deletes) a pairing offer.
func (c *Client) ClaimPairing(ctx context.Context, id string) (protocol.ClaimResponse, error) {
	var out protocol.ClaimResponse
	err := c.json(ctx, "POST", "/v1/pairing/"+url.PathEscape(id)+"/claim", struct{}{}, &out)
	return out, err
}

// Events subscribes to change nudges and calls fn with each cursor until
// ctx is done or the stream breaks. It returns nil only when ctx was
// cancelled.
func (c *Client) Events(ctx context.Context, fn func(cursor int64)) error {
	hdr := http.Header{}
	hdr.Set("Accept", "text/event-stream")
	res, err := c.do(ctx, "GET", "/v1/events", hdr, nil)
	if err != nil {
		if ctx.Err() != nil {
			return nil
		}
		return err
	}
	defer res.Body.Close()
	sc := bufio.NewScanner(res.Body)
	var event string
	for sc.Scan() {
		line := sc.Text()
		switch {
		case strings.HasPrefix(line, "event:"):
			event = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
		case strings.HasPrefix(line, "data:") && event == "change":
			var ce protocol.ChangeEvent
			if json.Unmarshal([]byte(strings.TrimSpace(strings.TrimPrefix(line, "data:"))), &ce) == nil {
				fn(ce.Cursor)
			}
		case line == "":
			event = ""
		}
	}
	if ctx.Err() != nil {
		return nil
	}
	if err := sc.Err(); err != nil {
		return err
	}
	return errors.New("sync: event stream closed by the server")
}
