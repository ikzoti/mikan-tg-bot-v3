package plus

import (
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

	"mikanbot/internal/v3"
)

// KV is the addon's persistent key-value store in the panel (/api/v1/addon/kv).
type KV struct {
	base      string
	tokenFn   func() string
	refreshFn func(ctx context.Context, staleToken string) error
	hc        *http.Client
}

// NewKV creates a KV client with a static bearer token (used in tests and pagedemo).
// Base may be either "<url>/api/v1/addon" or any prefix serving "/kv" and "/kv/{key}".
func NewKV(base, token string, hc *http.Client) *KV {
	if hc == nil {
		hc = &http.Client{Timeout: 15 * time.Second}
	}
	return &KV{
		base:    strings.TrimRight(base, "/"),
		tokenFn: func() string { return token },
		hc:      hc,
	}
}

// NewKVWithClient creates a v3 KV client backed by a rotating mat_ session token.
func NewKVWithClient(c *v3.Client) *KV {
	return &KV{
		base:      c.BaseURL() + "/api/v1/addon",
		tokenFn:   c.Token,
		refreshFn: c.RefreshIfNeeded,
		hc:        c.HTTPClient(),
	}
}

var (
	ErrNotFound = errors.New("kv: not found")
	ErrConflict = errors.New("kv: conflict")
)

func (k *KV) do(ctx context.Context, method, key string, q url.Values, body []byte, hdr map[string]string) (*http.Response, []byte, error) {
	u := k.base + "/kv/" + url.PathEscape(key)
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	for attempt := range 2 {
		tok := ""
		if k.tokenFn != nil {
			tok = k.tokenFn()
		}
		var rd io.Reader
		if body != nil {
			rd = bytes.NewReader(body)
		}
		req, err := http.NewRequestWithContext(ctx, method, u, rd)
		if err != nil {
			return nil, nil, err
		}
		if tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
		for h, v := range hdr {
			req.Header.Set(h, v)
		}
		resp, err := k.hc.Do(req)
		if err != nil {
			return nil, nil, fmt.Errorf("kv %s %s: %w", method, key, err)
		}
		b, readErr := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		resp.Body.Close()
		if readErr != nil {
			return nil, nil, readErr
		}
		if attempt == 0 && resp.StatusCode == http.StatusUnauthorized && k.refreshFn != nil {
			if k.refreshFn(ctx, tok) == nil {
				continue
			}
		}
		switch resp.StatusCode {
		case http.StatusOK, http.StatusNoContent:
			return resp, b, nil
		case http.StatusNotFound:
			return resp, nil, ErrNotFound
		case http.StatusPreconditionFailed, http.StatusConflict:
			return resp, nil, ErrConflict
		}
		return resp, nil, fmt.Errorf("kv %s %s: HTTP %d: %s", method, key, resp.StatusCode, strings.TrimSpace(string(b)))
	}
	return nil, nil, fmt.Errorf("kv %s %s: unauthorized after refresh", method, key)
}

// Get returns the value under key and its version.
func (k *KV) Get(ctx context.Context, key string) ([]byte, int64, error) {
	resp, b, err := k.do(ctx, http.MethodGet, key, nil, nil, nil)
	if err != nil {
		return nil, 0, err
	}
	v, _ := strconv.ParseInt(strings.Trim(resp.Header.Get("ETag"), `"`), 10, 64)
	return b, v, nil
}

// Put writes value under key. ifVersion > 0 writes only over that version (CAS),
// ifVersion < 0 writes only when absent (?if_absent=1); 0 writes unconditionally.
func (k *KV) Put(ctx context.Context, key string, value []byte, ifVersion int64, ttl time.Duration) (int64, error) {
	q := url.Values{}
	hdr := map[string]string{"Content-Type": "application/octet-stream"}
	switch {
	case ifVersion > 0:
		hdr["If-Match"] = `"` + strconv.FormatInt(ifVersion, 10) + `"`
	case ifVersion < 0:
		q.Set("if_absent", "1")
	}
	if ttl > 0 {
		q.Set("ttl", strconv.FormatInt(int64(ttl/time.Second), 10))
	}
	resp, b, err := k.do(ctx, http.MethodPut, key, q, value, hdr)
	if err != nil {
		return 0, err
	}
	var out struct {
		Version int64 `json:"version"`
	}
	_ = json.Unmarshal(b, &out)
	if out.Version == 0 && resp != nil {
		out.Version, _ = strconv.ParseInt(strings.Trim(resp.Header.Get("ETag"), `"`), 10, 64)
	}
	return out.Version, nil
}

// Delete removes the value under key; a missing key is not an error.
func (k *KV) Delete(ctx context.Context, key string) error {
	_, _, err := k.do(ctx, http.MethodDelete, key, nil, nil, nil)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	return err
}

// Keys lists all keys under prefix in order using v3 cursor pagination (?prefix=&cursor=&limit=1000).
func (k *KV) Keys(ctx context.Context, prefix string) ([]string, error) {
	var out []string
	cursor := ""
	for range 1000 {
		q := url.Values{"prefix": {prefix}, "limit": {"1000"}}
		if cursor != "" {
			q.Set("cursor", cursor)
		}
		var page struct {
			Items []struct {
				Key string `json:"key"`
			} `json:"items"`
			NextCursor string `json:"next_cursor"`
			// Backward-compatible fallback fields for older mocks.
			Keys []struct {
				Key string `json:"key"`
			} `json:"keys"`
			Next string `json:"next"`
		}
		var lastStatus int
		var decoded bool
		for attempt := range 2 {
			tok := ""
			if k.tokenFn != nil {
				tok = k.tokenFn()
			}
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, k.base+"/kv?"+q.Encode(), nil)
			if err != nil {
				return nil, err
			}
			if tok != "" {
				req.Header.Set("Authorization", "Bearer "+tok)
			}
			resp, err := k.hc.Do(req)
			if err != nil {
				return nil, err
			}
			lastStatus = resp.StatusCode
			decErr := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&page)
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
			resp.Body.Close()
			if attempt == 0 && lastStatus == http.StatusUnauthorized && k.refreshFn != nil {
				if k.refreshFn(ctx, tok) == nil {
					continue
				}
			}
			if lastStatus != http.StatusOK {
				return nil, fmt.Errorf("kv list: HTTP %d", lastStatus)
			}
			if decErr != nil {
				return nil, decErr
			}
			decoded = true
			break
		}
		if !decoded {
			return nil, fmt.Errorf("kv list: HTTP %d", lastStatus)
		}
		for _, x := range page.Items {
			out = append(out, x.Key)
		}
		for _, x := range page.Keys {
			out = append(out, x.Key)
		}
		next := page.NextCursor
		if next == "" {
			next = page.Next
		}
		if next == "" || next == cursor {
			return out, nil
		}
		cursor = next
	}
	return out, errors.New("kv list: pagination did not terminate")
}

// Update performs optimistic read-modify-write under key.
func Update[T any](ctx context.Context, k *KV, key string, change func(v *T) bool) (T, error) {
	for range 8 {
		var v T
		b, ver, err := k.Get(ctx, key)
		switch {
		case errors.Is(err, ErrNotFound):
			ver = -1
		case err != nil:
			return v, err
		default:
			if err := json.Unmarshal(b, &v); err != nil {
				return v, fmt.Errorf("kv %s: %w", key, err)
			}
		}
		if !change(&v) {
			return v, nil
		}
		nb, err := json.Marshal(v)
		if err != nil {
			return v, err
		}
		if _, err := k.Put(ctx, key, nb, ver, 0); errors.Is(err, ErrConflict) {
			continue
		} else if err != nil {
			return v, err
		}
		return v, nil
	}
	var zero T
	return zero, fmt.Errorf("kv %s: too many writers at once", key)
}
