// Package client is a thin wrapper around the generated Core-API client in
// internal/coreapi. It adds authentication, pagination, clear transport and
// firmware errors, an optional read-only guard and per-activity locking.
package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/bpolly/terraform-provider-ucremote/internal/coreapi"
)

// ErrNotFound is returned for HTTP 404 responses.
var ErrNotFound = errors.New("not found")

// ErrReadOnly is returned when a write is attempted on a read-only client.
var ErrReadOnly = errors.New("provider is configured read_only; refusing write request")

// APIError is a non-2xx response from the remote.
type APIError struct {
	Method  string
	Path    string
	Status  int
	Code    string
	Message string
}

func (e *APIError) Error() string {
	msg := e.Message
	if e.Code != "" {
		msg = e.Code + ": " + msg
	}
	return fmt.Sprintf("%s %s: HTTP %d %s", e.Method, e.Path, e.Status, strings.TrimSpace(msg))
}

func (e *APIError) Is(target error) bool {
	return target == ErrNotFound && e.Status == http.StatusNotFound
}

// Config configures a Client.
type Config struct {
	Host     string
	APIKey   string
	Username string // optional basic auth (simulator: web-configurator)
	Password string
	ReadOnly bool
	Timeout  time.Duration
}

// Client talks to one remote.
type Client struct {
	api      *coreapi.Client
	base     *url.URL
	readOnly bool

	locks sync.Map // activity id -> *sync.Mutex

	catalogMu sync.Mutex
	catalog   map[string]CommandMetadata // nil until fetched successfully

	versionMu sync.Mutex
	version   *Version
}

// New creates a client. Host may be "192.0.2.1", "http://host" or "http://host/api".
func New(cfg Config) (*Client, error) {
	if cfg.Host == "" {
		return nil, errors.New("host is required (set host or UC_HOST)")
	}
	raw := cfg.Host
	if !strings.Contains(raw, "://") {
		raw = "http://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("invalid host %q: %w", cfg.Host, err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, fmt.Errorf("invalid host %q: scheme must be http or https", cfg.Host)
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, fmt.Errorf("invalid host %q: must be an origin, optionally ending in /api", cfg.Host)
	}
	if p := strings.TrimSuffix(u.Path, "/"); p != "" && p != "/api" {
		return nil, fmt.Errorf("invalid host %q: must be an origin, optionally ending in /api", cfg.Host)
	}
	u.Path = "/api/"
	if cfg.Timeout == 0 {
		cfg.Timeout = 30 * time.Second
	}
	c := &Client{base: u, readOnly: cfg.ReadOnly}
	httpClient := &http.Client{
		Timeout: cfg.Timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return errors.New("redirects are not followed")
		},
	}
	api, err := coreapi.NewClient(u.String(),
		coreapi.WithHTTPClient(&guard{next: httpClient, readOnly: cfg.ReadOnly}),
		coreapi.WithRequestEditorFn(func(_ context.Context, r *http.Request) error {
			r.Header.Set("Accept", "application/json")
			switch {
			case cfg.APIKey != "":
				r.Header.Set("Authorization", "Bearer "+cfg.APIKey)
			case cfg.Username != "":
				r.SetBasicAuth(cfg.Username, cfg.Password)
			}
			return nil
		}))
	if err != nil {
		return nil, err
	}
	c.api = api
	return c, nil
}

// guard refuses non-GET requests when read-only. It is the last line of
// defence: it sits below the generated client so no code path can bypass it.
type guard struct {
	next     coreapi.HttpRequestDoer
	readOnly bool
}

func (g *guard) Do(r *http.Request) (*http.Response, error) {
	if g.readOnly && r.Method != http.MethodGet && r.Method != http.MethodHead {
		return nil, fmt.Errorf("%s %s: %w", r.Method, r.URL.Path, ErrReadOnly)
	}
	return g.next.Do(r)
}

// ReadOnly reports whether writes are refused.
func (c *Client) ReadOnly() bool { return c.readOnly }

// Host returns the remote origin.
func (c *Client) Host() string { return c.base.Scheme + "://" + c.base.Host }

// Lock serialises all writes that touch one activity. Activity, button and
// page resources all PATCH the same activity document.
func (c *Client) Lock(activityID string) func() {
	m, _ := c.locks.LoadOrStore(activityID, &sync.Mutex{})
	mu := m.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

// do runs a generated-client call and decodes a JSON body into out.
func (c *Client) do(method, path string, call func() (*http.Response, error), out any) (http.Header, error) {
	resp, err := call()
	if err != nil {
		return nil, transportError(method, path, c.Host(), err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return nil, transportError(method, path, c.Host(), err)
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		apiErr := &APIError{Method: method, Path: path, Status: resp.StatusCode}
		var m struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		}
		if json.Unmarshal(body, &m) == nil {
			apiErr.Code, apiErr.Message = m.Code, m.Message
		}
		if resp.StatusCode == http.StatusUnauthorized {
			apiErr.Message += " (check api_key / UC_API_KEY)"
		}
		return resp.Header, apiErr
	}
	if out != nil && len(bytes.TrimSpace(body)) > 0 {
		if err := Decode(body, out); err != nil {
			return resp.Header, fmt.Errorf("%s %s: %w", method, path, err)
		}
	}
	return resp.Header, nil
}

func transportError(method, path, host string, err error) error {
	if errors.Is(err, ErrReadOnly) {
		return err
	}
	hint := ""
	var opErr *net.OpError
	switch {
	case errors.As(err, &opErr) && strings.Contains(err.Error(), "no route to host"):
		hint = " The remote may be asleep (wake it), or on macOS the process running Terraform may lack Local Network permission (System Settings > Privacy & Security > Local Network)."
	case errors.Is(err, context.DeadlineExceeded) || strings.Contains(err.Error(), "Client.Timeout"):
		hint = " The remote did not answer in time; it may be asleep or busy."
	case strings.Contains(err.Error(), "connection refused"):
		hint = " Nothing is listening at this address; check host."
	}
	outcome := ""
	if method != http.MethodGet {
		outcome = " The write outcome is unknown; run terraform plan/refresh before retrying."
	}
	return fmt.Errorf("remote %s unreachable (%s %s): %v.%s%s", host, method, path, err, hint, outcome)
}

func body(v any) (io.Reader, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, err
	}
	return bytes.NewReader(b), nil
}

const jsonCT = "application/json"

// paginate fetches every page of a list endpoint.
func paginate[T any](fetch func(page, limit int32) (http.Header, []T, error)) ([]T, error) {
	var out []T
	const limit = 100
	for page := int32(1); page <= 1000; page++ {
		h, items, err := fetch(page, limit)
		if err != nil {
			return nil, err
		}
		out = append(out, items...)
		if cnt := h.Get("Pagination-Count"); cnt != "" {
			var total int
			if _, err := fmt.Sscan(cnt, &total); err == nil && len(out) >= total {
				return out, nil
			}
		}
		if len(items) < limit {
			return out, nil
		}
	}
	return nil, errors.New("pagination limit exceeded")
}

// ---- info ----

// Version reads /pub/version (cached per client).
func (c *Client) Version(ctx context.Context) (*Version, error) {
	c.versionMu.Lock()
	defer c.versionMu.Unlock()
	if c.version != nil {
		return c.version, nil
	}
	var v Version
	if _, err := c.do("GET", "/pub/version", func() (*http.Response, error) { return c.api.GetVersion(ctx) }, &v); err != nil {
		return nil, err
	}
	c.version = &v
	return c.version, nil
}

// CheckFirmware returns an error when the remote's API/core version differs
// from the one recorded at plan time. Core can change silently (auto-update),
// and a change mid-run can invalidate validated plans.
func (c *Client) CheckFirmware(ctx context.Context, expectAPI, expectCore string) error {
	c.versionMu.Lock()
	c.version = nil
	c.versionMu.Unlock()
	v, err := c.Version(ctx)
	if err != nil {
		return err
	}
	if (expectAPI != "" && v.API != expectAPI) || (expectCore != "" && v.Core != expectCore) {
		return fmt.Errorf("remote firmware changed (api %s -> %s, core %s -> %s); run terraform plan again and review it before applying",
			expectAPI, v.API, expectCore, v.Core)
	}
	return nil
}

// ---- activities ----

// ListActivities lists activity summaries.
func (c *Client) ListActivities(ctx context.Context) ([]Activity, error) {
	return paginate(func(page, limit int32) (http.Header, []Activity, error) {
		var out []Activity
		h, err := c.do("GET", "/activities", func() (*http.Response, error) {
			return c.api.GetActivities(ctx, &coreapi.GetActivitiesParams{Page: &page, Limit: &limit})
		}, &out)
		return h, out, err
	})
}

// GetActivity reads one activity.
func (c *Client) GetActivity(ctx context.Context, id string) (*Activity, error) {
	var a Activity
	if _, err := c.do("GET", "/activities/"+id, func() (*http.Response, error) { return c.api.GetActivity(ctx, id) }, &a); err != nil {
		return nil, err
	}
	return &a, nil
}

// GetActivityRaw reads one activity as a generic JSON document (for
// read-modify-write PATCHes that must preserve fields this provider does not
// model, such as error_policy).
func (c *Client) GetActivityRaw(ctx context.Context, id string) (map[string]any, error) {
	var a map[string]any
	if _, err := c.do("GET", "/activities/"+id, func() (*http.Response, error) { return c.api.GetActivity(ctx, id) }, &a); err != nil {
		return nil, err
	}
	return a, nil
}

// GetMacroRaw reads one macro as a generic JSON document.
func (c *Client) GetMacroRaw(ctx context.Context, id string) (map[string]any, error) {
	var m map[string]any
	if _, err := c.do("GET", "/macros/"+id, func() (*http.Response, error) { return c.api.GetMacro(ctx, id) }, &m); err != nil {
		return nil, err
	}
	return m, nil
}

// CreateActivity creates an activity and returns it.
func (c *Client) CreateActivity(ctx context.Context, req map[string]any) (*Activity, error) {
	r, err := body(req)
	if err != nil {
		return nil, err
	}
	var a Activity
	if _, err := c.do("POST", "/activities", func() (*http.Response, error) {
		return c.api.CreateActivityWithBody(ctx, jsonCT, r)
	}, &a); err != nil {
		return nil, err
	}
	return &a, nil
}

// UpdateActivity PATCHes an activity. Read-only option fields are stripped
// first (mirrors uc-config engine.update).
func (c *Client) UpdateActivity(ctx context.Context, id string, req map[string]any) error {
	StripReadOnly(req)
	r, err := body(req)
	if err != nil {
		return err
	}
	_, err = c.do("PATCH", "/activities/"+id, func() (*http.Response, error) {
		return c.api.UpdateActivityWithBody(ctx, id, jsonCT, r)
	}, nil)
	return err
}

// DeleteActivity deletes an activity.
func (c *Client) DeleteActivity(ctx context.Context, id string) error {
	_, err := c.do("DELETE", "/activities/"+id, func() (*http.Response, error) { return c.api.DeleteActivity(ctx, id) }, nil)
	return err
}

// GetButton reads one button mapping of an activity.
func (c *Client) GetButton(ctx context.Context, activityID, button string) (*ButtonMapping, error) {
	var b ButtonMapping
	path := "/activities/" + activityID + "/buttons/" + button
	if _, err := c.do("GET", path, func() (*http.Response, error) {
		return c.api.GetActivityButtonMapping(ctx, activityID, button)
	}, &b); err != nil {
		return nil, err
	}
	return &b, nil
}

// SetButton PATCHes one button mapping (short_press and/or long_press).
func (c *Client) SetButton(ctx context.Context, activityID, button string, req map[string]any) error {
	r, err := body(req)
	if err != nil {
		return err
	}
	path := "/activities/" + activityID + "/buttons/" + button
	_, err = c.do("PATCH", path, func() (*http.Response, error) {
		return c.api.UpdateActivityButtonMappingWithBody(ctx, activityID, button, jsonCT, r)
	}, nil)
	return err
}

// ClearButtonPress removes one press type of a button mapping.
func (c *Client) ClearButtonPress(ctx context.Context, activityID, button, press string) error {
	path := "/activities/" + activityID + "/buttons/" + button + "/" + press
	_, err := c.do("DELETE", path, func() (*http.Response, error) {
		return c.api.DeleteActivityButtonPressMapping(ctx, activityID, button, coreapi.DeleteActivityButtonPressMappingParamsButtonPress(press))
	}, nil)
	return err
}

// ClearButton removes a button mapping entirely.
func (c *Client) ClearButton(ctx context.Context, activityID, button string) error {
	path := "/activities/" + activityID + "/buttons/" + button
	_, err := c.do("DELETE", path, func() (*http.Response, error) {
		return c.api.DeleteActivityButtonMapping(ctx, activityID, button)
	}, nil)
	return err
}

// GetPage reads one page of an activity.
func (c *Client) GetPage(ctx context.Context, activityID, pageID string) (*Page, error) {
	var p Page
	path := "/activities/" + activityID + "/ui/pages/" + pageID
	if _, err := c.do("GET", path, func() (*http.Response, error) {
		return c.api.GetActivityUiPage(ctx, activityID, pageID)
	}, &p); err != nil {
		return nil, err
	}
	return &p, nil
}

// ListPages reads all pages of an activity in display order.
func (c *Client) ListPages(ctx context.Context, activityID string) ([]Page, error) {
	var out []Page
	path := "/activities/" + activityID + "/ui/pages"
	if _, err := c.do("GET", path, func() (*http.Response, error) { return c.api.GetActivityUiPages(ctx, activityID) }, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// CreatePage creates a page and returns its ID.
func (c *Client) CreatePage(ctx context.Context, activityID string, req map[string]any) (string, error) {
	r, err := body(req)
	if err != nil {
		return "", err
	}
	var out struct {
		PageID string `json:"page_id"`
	}
	path := "/activities/" + activityID + "/ui/pages"
	if _, err := c.do("POST", path, func() (*http.Response, error) {
		return c.api.CreateActivityUiPageWithBody(ctx, activityID, jsonCT, r)
	}, &out); err != nil {
		return "", err
	}
	if out.PageID == "" {
		return "", fmt.Errorf("POST %s returned no page_id", path)
	}
	return out.PageID, nil
}

// UpdatePage PATCHes a page.
func (c *Client) UpdatePage(ctx context.Context, activityID, pageID string, req map[string]any) error {
	r, err := body(req)
	if err != nil {
		return err
	}
	path := "/activities/" + activityID + "/ui/pages/" + pageID
	_, err = c.do("PATCH", path, func() (*http.Response, error) {
		return c.api.UpdateActivityUiPageWithBody(ctx, activityID, pageID, jsonCT, r)
	}, nil)
	return err
}

// DeletePage deletes a page.
func (c *Client) DeletePage(ctx context.Context, activityID, pageID string) error {
	path := "/activities/" + activityID + "/ui/pages/" + pageID
	_, err := c.do("DELETE", path, func() (*http.Response, error) { return c.api.DeleteActivityUiPage(ctx, activityID, pageID) }, nil)
	return err
}

// ---- macros ----

// ListMacros lists macro summaries.
func (c *Client) ListMacros(ctx context.Context) ([]Macro, error) {
	return paginate(func(page, limit int32) (http.Header, []Macro, error) {
		var out []Macro
		h, err := c.do("GET", "/macros", func() (*http.Response, error) {
			return c.api.GetMacros(ctx, &coreapi.GetMacrosParams{Page: &page, Limit: &limit})
		}, &out)
		return h, out, err
	})
}

// GetMacro reads one macro.
func (c *Client) GetMacro(ctx context.Context, id string) (*Macro, error) {
	var m Macro
	if _, err := c.do("GET", "/macros/"+id, func() (*http.Response, error) { return c.api.GetMacro(ctx, id) }, &m); err != nil {
		return nil, err
	}
	return &m, nil
}

// CreateMacro creates a macro.
func (c *Client) CreateMacro(ctx context.Context, req map[string]any) (*Macro, error) {
	r, err := body(req)
	if err != nil {
		return nil, err
	}
	var m Macro
	if _, err := c.do("POST", "/macros", func() (*http.Response, error) { return c.api.CreateMacroWithBody(ctx, jsonCT, r) }, &m); err != nil {
		return nil, err
	}
	return &m, nil
}

// UpdateMacro PATCHes a macro (read-only fields stripped).
func (c *Client) UpdateMacro(ctx context.Context, id string, req map[string]any) error {
	StripReadOnly(req)
	r, err := body(req)
	if err != nil {
		return err
	}
	_, err = c.do("PATCH", "/macros/"+id, func() (*http.Response, error) { return c.api.UpdateMacroWithBody(ctx, id, jsonCT, r) }, nil)
	return err
}

// DeleteMacro deletes a macro.
func (c *Client) DeleteMacro(ctx context.Context, id string) error {
	_, err := c.do("DELETE", "/macros/"+id, func() (*http.Response, error) { return c.api.DeleteMacro(ctx, id) }, nil)
	return err
}

// ---- entities / integrations / catalog ----

// ListEntities lists configured entities, optionally filtered.
func (c *Client) ListEntities(ctx context.Context, entityTypes, integrationIDs string) ([]Entity, error) {
	return paginate(func(page, limit int32) (http.Header, []Entity, error) {
		p := &coreapi.GetEntitiesParams{Page: &page, Limit: &limit}
		if entityTypes != "" {
			p.EntityTypes = &entityTypes
		}
		if integrationIDs != "" {
			p.IntgIds = &integrationIDs
		}
		var out []Entity
		h, err := c.do("GET", "/entities", func() (*http.Response, error) { return c.api.GetEntities(ctx, p) }, &out)
		return h, out, err
	})
}

// GetEntity reads one entity.
func (c *Client) GetEntity(ctx context.Context, id string) (*Entity, error) {
	var e Entity
	if _, err := c.do("GET", "/entities/"+id, func() (*http.Response, error) { return c.api.GetEntity(ctx, id) }, &e); err != nil {
		return nil, err
	}
	return &e, nil
}

// ListIntegrations lists integration instances.
func (c *Client) ListIntegrations(ctx context.Context) ([]Integration, error) {
	return paginate(func(page, limit int32) (http.Header, []Integration, error) {
		var out []Integration
		h, err := c.do("GET", "/intg/instances", func() (*http.Response, error) {
			return c.api.GetIntegrations(ctx, &coreapi.GetIntegrationsParams{Page: &page, Limit: &limit})
		}, &out)
		return h, out, err
	})
}

// CommandCatalog returns /cfg/entity/commands keyed by command id. Only a
// successful response is cached, so a transient failure is retried.
func (c *Client) CommandCatalog(ctx context.Context) (map[string]CommandMetadata, error) {
	c.catalogMu.Lock()
	defer c.catalogMu.Unlock()
	if c.catalog != nil {
		return c.catalog, nil
	}
	var list []CommandMetadata
	if _, err := c.do("GET", "/cfg/entity/commands", func() (*http.Response, error) {
		return c.api.GetEntityCommandMetadata(ctx)
	}, &list); err != nil {
		return nil, err
	}
	catalog := make(map[string]CommandMetadata, len(list))
	for _, m := range list {
		catalog[m.ID] = m
	}
	c.catalog = catalog
	return catalog, nil
}

// IsNotFound reports whether err is an HTTP 404.
func IsNotFound(err error) bool { return errors.Is(err, ErrNotFound) }

// StripReadOnly removes read-only option fields from an activity/macro
// PATCH body: included_entities, editable, activity_group, button_mapping,
// user_interface. entity_ids is preserved.
func StripReadOnly(req map[string]any) {
	opts, ok := req["options"].(map[string]any)
	if !ok {
		return
	}
	for _, k := range []string{"included_entities", "editable", "activity_group", "button_mapping", "user_interface"} {
		delete(opts, k)
	}
}
