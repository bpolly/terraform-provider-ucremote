package client

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestNewHostValidation(t *testing.T) {
	for _, h := range []string{"192.0.2.1", "http://192.0.2.1", "http://remote.local/api", "https://r:8443/api/"} {
		if _, err := New(Config{Host: h}); err != nil {
			t.Errorf("%s: %v", h, err)
		}
	}
	for _, h := range []string{"", "ftp://x", "http://u:p@x", "http://x/other", "http://x/?a=1"} {
		if _, err := New(Config{Host: h}); err == nil {
			t.Errorf("%q accepted", h)
		}
	}
}

func TestReadOnlyGuardBlocksWrites(t *testing.T) {
	var writes atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			writes.Add(1)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"entity_id":"a","name":{"en":"A"},"options":{}}`)
	}))
	defer srv.Close()
	c, err := New(Config{Host: srv.URL, APIKey: "k", ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := c.GetActivity(ctx, "a"); err != nil {
		t.Fatalf("GET refused: %v", err)
	}
	calls := []func() error{
		func() error { return c.UpdateActivity(ctx, "a", map[string]any{"name": map[string]string{"en": "x"}}) },
		func() error { _, err := c.CreateMacro(ctx, map[string]any{}); return err },
		func() error { return c.DeleteActivity(ctx, "a") },
		func() error { return c.SetButton(ctx, "a", "MUTE", map[string]any{}) },
		func() error { return c.DeletePage(ctx, "a", "p") },
	}
	for i, call := range calls {
		if err := call(); !errors.Is(err, ErrReadOnly) {
			t.Errorf("call %d: err = %v, want ErrReadOnly", i, err)
		}
	}
	if writes.Load() != 0 {
		t.Fatalf("%d write requests reached the server", writes.Load())
	}
}

func TestAuthAndErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer secret" {
			w.WriteHeader(401)
			_, _ = fmt.Fprint(w, `{"code":"UNAUTHORIZED","message":"bad key"}`)
			return
		}
		if strings.HasSuffix(r.URL.Path, "/missing") {
			w.WriteHeader(404)
			return
		}
		w.WriteHeader(400)
		_, _ = fmt.Fprint(w, `{"code":"BAD_REQUEST","message":"Missing remote.send parameter: repeat"}`)
	}))
	defer srv.Close()
	ctx := context.Background()
	bad, _ := New(Config{Host: srv.URL, APIKey: "wrong"})
	if _, err := bad.GetActivity(ctx, "x"); err == nil || !strings.Contains(err.Error(), "UC_API_KEY") {
		t.Fatalf("401 error lacks hint: %v", err)
	}
	c, _ := New(Config{Host: srv.URL, APIKey: "secret"})
	if _, err := c.GetActivity(ctx, "missing"); !IsNotFound(err) {
		t.Fatalf("404 not mapped: %v", err)
	}
	err := c.SetButton(ctx, "a", "MUTE", map[string]any{})
	if err == nil || !strings.Contains(err.Error(), "Missing remote.send parameter: repeat") {
		t.Fatalf("API message lost: %v", err)
	}
	if strings.Contains(err.Error(), "secret") {
		t.Fatal("API key leaked into error")
	}
}

func TestUnreachable(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	url := srv.URL
	srv.Close()
	c, _ := New(Config{Host: url, APIKey: "k"})
	_, err := c.Version(context.Background())
	if err == nil || !strings.Contains(err.Error(), "unreachable") {
		t.Fatalf("got %v", err)
	}
	err = c.DeleteMacro(context.Background(), "m")
	if err == nil || !strings.Contains(err.Error(), "write outcome is unknown") {
		t.Fatalf("write transport error lacks outcome warning: %v", err)
	}
}

func TestFirmwareCheck(t *testing.T) {
	core := "1.0.0"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = fmt.Fprintf(w, `{"model":"UCR3","api":"0.57.2","core":%q}`, core)
	}))
	defer srv.Close()
	c, _ := New(Config{Host: srv.URL, APIKey: "k"})
	ctx := context.Background()
	if err := c.CheckFirmware(ctx, "0.57.2", "1.0.0"); err != nil {
		t.Fatal(err)
	}
	core = "1.1.0"
	if err := c.CheckFirmware(ctx, "0.57.2", "1.0.0"); err == nil || !strings.Contains(err.Error(), "firmware changed") {
		t.Fatalf("firmware change not detected: %v", err)
	}
}

func TestPagination(t *testing.T) {
	const total = 230
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var page, limit int
		_, _ = fmt.Sscan(r.URL.Query().Get("page"), &page)
		_, _ = fmt.Sscan(r.URL.Query().Get("limit"), &limit)
		w.Header().Set("Pagination-Count", fmt.Sprint(total))
		var items []string
		for i := (page - 1) * limit; i < page*limit && i < total; i++ {
			items = append(items, fmt.Sprintf(`{"entity_id":"e%d","entity_type":"light","integration_id":"i","name":{}}`, i))
		}
		_, _ = fmt.Fprintf(w, "[%s]", strings.Join(items, ","))
	}))
	defer srv.Close()
	c, _ := New(Config{Host: srv.URL, APIKey: "k"})
	list, err := c.ListEntities(context.Background(), "", "")
	if err != nil || len(list) != total || list[total-1].EntityID != "e229" {
		t.Fatalf("got %d items, err %v", len(list), err)
	}
}

func TestStripReadOnly(t *testing.T) {
	req := map[string]any{"options": map[string]any{
		"included_entities": 1, "editable": 1, "activity_group": 1, "button_mapping": 1, "user_interface": 1,
		"entity_ids": []string{"a"}, "sequences": 1,
	}}
	StripReadOnly(req)
	opts := req["options"].(map[string]any)
	if len(opts) != 2 || opts["entity_ids"] == nil || opts["sequences"] == nil {
		t.Fatalf("got %v", opts)
	}
}

func TestEntityHelpers(t *testing.T) {
	var e Entity
	if err := Decode([]byte(`{"entity_id":"x","attributes":{"source_list":["A","B"]},"options":{"simple_commands":["S1"]}}`), &e); err != nil {
		t.Fatal(err)
	}
	if l, ok := e.SourceList(); !ok || len(l) != 2 {
		t.Fatalf("source list %v %v", l, ok)
	}
	if s := e.SimpleCommands(); len(s) != 1 || s[0] != "S1" {
		t.Fatalf("simple %v", s)
	}
	var onkyo Entity
	_ = Decode([]byte(`{"entity_id":"y","attributes":{"source":"x"}}`), &onkyo)
	if _, ok := onkyo.SourceList(); ok {
		t.Fatal("missing source_list reported as published")
	}
}
