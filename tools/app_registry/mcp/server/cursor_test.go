package server

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"testing"

	pb "github.com/whale-net/everything/tools/app_registry/protos"
)

type cursorTestFilters struct {
	Domain string `json:"domain"`
	Env    string `json:"env"`
}

// cursorTestSizes covers empty, one, exactly one page, one past, and many.
var cursorTestSizes = []int{0, 1, MCPPageSize, MCPPageSize + 1, 3*MCPPageSize + 7}

func cursorTestItems(n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = "item-" + strconv.Itoa(i)
	}
	return out
}

// cursorTestDrain follows cursors to the end, asserting each page's
// PageInfo is self-consistent, and returns every item seen.
func cursorTestDrain(t *testing.T, next func(cursor string) (Page[string], error)) []string {
	t.Helper()
	var all []string
	cursor := ""
	for i := 0; ; i++ {
		if i > 1000 {
			t.Fatal("pagination did not terminate")
		}
		page, err := next(cursor)
		if err != nil {
			t.Fatalf("page %d: %v", i, err)
		}
		if len(page.Items) > MCPPageSize {
			t.Fatalf("page %d has %d items, more than MCPPageSize", i, len(page.Items))
		}
		if page.More != (page.NextCursor != "") {
			t.Fatalf("page %d: More=%v but NextCursor=%q", i, page.More, page.NextCursor)
		}
		if page.More && len(page.Items) == 0 {
			t.Fatalf("page %d: More with no items", i)
		}
		all = append(all, page.Items...)
		if !page.More {
			return all
		}
		cursor = page.NextCursor
	}
}

func cursorTestAssertExactlyOnce(t *testing.T, got, want []string) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("got %d items, want %d", len(got), len(want))
	}
	seen := map[string]bool{}
	for i, v := range got {
		if seen[v] {
			t.Fatalf("item %q returned twice", v)
		}
		seen[v] = true
		if v != want[i] {
			t.Fatalf("item %d = %q, want %q (order not preserved)", i, v, want[i])
		}
	}
}

func TestPaginateSliceYieldsEveryItemExactlyOnce(t *testing.T) {
	filters := cursorTestFilters{Domain: "manmanv2"}
	for _, n := range cursorTestSizes {
		t.Run(strconv.Itoa(n), func(t *testing.T) {
			items := cursorTestItems(n)
			got := cursorTestDrain(t, func(c string) (Page[string], error) {
				return PaginateSlice("list_environments", filters, c, items)
			})
			cursorTestAssertExactlyOnce(t, got, items)
		})
	}
}

func TestPaginateSliceExactPageHasNoMore(t *testing.T) {
	page, err := PaginateSlice("list_environments", nil, "", cursorTestItems(MCPPageSize))
	if err != nil {
		t.Fatal(err)
	}
	if page.More || page.NextCursor != "" {
		t.Fatalf("exactly one page should report no more, got %+v", page.PageInfo)
	}
}

// cursorTestRegistryFetch serves items in registry pages of regPage items,
// with page tokens that are the next offset, like the registry's.
func cursorTestRegistryFetch(items []string, regPage int, calls *int) RegistryFetch[string] {
	return func(_ context.Context, token string, size int32) ([]string, string, error) {
		*calls++
		off := 0
		if token != "" {
			n, err := strconv.Atoi(token)
			if err != nil {
				return nil, "", fmt.Errorf("bad token %q", token)
			}
			off = n
		}
		n := min(int(size), regPage)
		end := min(off+n, len(items))
		next := ""
		if end < len(items) {
			next = strconv.Itoa(end)
		}
		return items[off:end], next, nil
	}
}

func TestPaginateRegistryYieldsEveryItemExactlyOnce(t *testing.T) {
	filters := cursorTestFilters{Domain: "leaflab", Env: "dev"}
	// Registry pages smaller than, equal to, and not dividing MCPPageSize.
	for _, regPage := range []int{1, 7, MCPPageSize, MCPPageSize + 13} {
		for _, n := range cursorTestSizes {
			t.Run(fmt.Sprintf("reg%d/items%d", regPage, n), func(t *testing.T) {
				items := cursorTestItems(n)
				calls := 0
				fetch := cursorTestRegistryFetch(items, regPage, &calls)
				got := cursorTestDrain(t, func(c string) (Page[string], error) {
					return PaginateRegistry(context.Background(), "list_apps", filters, c, fetch)
				})
				cursorTestAssertExactlyOnce(t, got, items)
			})
		}
	}
}

func TestPaginateRegistryOverDiscoveryFake(t *testing.T) {
	f, reg := newDiscoveryFakeRegistry(t)
	f.PageCap = 9
	var want []string
	for i := 0; i < 2*MCPPageSize+3; i++ {
		name := fmt.Sprintf("app%03d", i)
		f.Apps = append(f.Apps, &pb.App{AppId: name, Domain: "d", Name: name, FullName: "d-" + name,
			Status: pb.AppStatus_APP_STATUS_ACTIVE})
		want = append(want, "d-"+name)
	}
	ctx := discoveryCallerCtx("cursor-caller-token")
	fetch := func(ctx context.Context, token string, size int32) ([]string, string, error) {
		resp, err := reg.App.ListApps(ctx, &pb.ListAppsRequest{Page: &pb.PageRequest{PageToken: token, PageSize: size}})
		if err != nil {
			return nil, "", err
		}
		var out []string
		for _, a := range resp.GetApps() {
			out = append(out, a.GetFullName())
		}
		return out, resp.GetPage().GetNextPageToken(), nil
	}
	got := cursorTestDrain(t, func(c string) (Page[string], error) {
		return PaginateRegistry(ctx, "list_apps", nil, c, fetch)
	})
	cursorTestAssertExactlyOnce(t, got, want)
	for _, c := range f.Calls() {
		if c.Auth != "Bearer cursor-caller-token" {
			t.Fatalf("registry call %s carried %q, want the caller's token", c.Method, c.Auth)
		}
	}
}

func TestPaginateRegistryPropagatesFetchError(t *testing.T) {
	boom := errors.New("registry down")
	_, err := PaginateRegistry(context.Background(), "list_apps", nil, "",
		func(context.Context, string, int32) ([]string, string, error) { return nil, "", boom })
	if !errors.Is(err, boom) {
		t.Fatalf("got %v, want the fetch error", err)
	}
}

// A registry that keeps returning the same token would loop forever.
func TestPaginateRegistryRejectsRepeatedToken(t *testing.T) {
	_, err := PaginateRegistry(context.Background(), "list_apps", nil, "",
		func(context.Context, string, int32) ([]string, string, error) { return []string{"a"}, "same", nil })
	if err == nil {
		t.Fatal("expected a repeated-page-token error")
	}
}

// cursorTestMidCursor is a cursor minted by tool under filters partway
// through a result set.
func cursorTestMidCursor(t *testing.T, tool string, filters any) string {
	t.Helper()
	page, err := PaginateSlice(tool, filters, "", cursorTestItems(MCPPageSize+5))
	if err != nil || !page.More {
		t.Fatalf("setup: %v %+v", err, page.PageInfo)
	}
	return page.NextCursor
}

func TestCursorFromOtherToolRejected(t *testing.T) {
	c := cursorTestMidCursor(t, "list_environments", nil)
	_, err := PaginateSlice("list_charts", nil, c, cursorTestItems(MCPPageSize+5))
	if !errors.Is(err, ErrInvalidCursor) {
		t.Fatalf("got %v, want ErrInvalidCursor", err)
	}
	if !strings.Contains(err.Error(), "list_environments") || !strings.Contains(err.Error(), "list_charts") {
		t.Fatalf("error %q should name both tools", err)
	}
	if _, err := DecodeCursor(c, "list_environments", nil); err != nil {
		t.Fatalf("the minting tool should still accept it: %v", err)
	}
}

func TestCursorWithChangedFiltersRejected(t *testing.T) {
	orig := cursorTestFilters{Domain: "manmanv2", Env: "dev"}
	c := cursorTestMidCursor(t, "get_promotion_history", orig)
	for _, changed := range []any{
		cursorTestFilters{Domain: "manmanv2", Env: "prod"},
		cursorTestFilters{Domain: "leaflab", Env: "dev"},
		nil,
	} {
		_, err := DecodeCursor(c, "get_promotion_history", changed)
		if !errors.Is(err, ErrInvalidCursor) || !strings.Contains(err.Error(), "different filters") {
			t.Fatalf("filters %+v: got %v, want a different-filters rejection", changed, err)
		}
	}
	if _, err := DecodeCursor(c, "get_promotion_history", orig); err != nil {
		t.Fatalf("same filters should decode: %v", err)
	}
}

func TestCursorFilterHashIgnoresFieldAndKeyOrder(t *testing.T) {
	a := map[string]any{"domain": "manmanv2", "env": "dev"}
	b := map[string]any{"env": "dev", "domain": "manmanv2"}
	c := EncodeCursor("list_apps", a, CursorState{Offset: 3})
	if _, err := DecodeCursor(c, "list_apps", b); err != nil {
		t.Fatalf("equal maps should match: %v", err)
	}
	if _, err := DecodeCursor(c, "list_apps", cursorTestFilters{Domain: "manmanv2", Env: "dev"}); err != nil {
		t.Fatalf("struct with the same JSON should match: %v", err)
	}
}

func TestTamperedCursorRejected(t *testing.T) {
	c := cursorTestMidCursor(t, "list_environments", nil)
	raw, err := base64.RawURLEncoding.DecodeString(c)
	if err != nil {
		t.Fatal(err)
	}
	var p map[string]any
	if err := json.Unmarshal(raw, &p); err != nil {
		t.Fatal(err)
	}
	p["o"] = float64(1)
	edited, _ := json.Marshal(p)
	cases := map[string]string{
		"edited offset": base64.RawURLEncoding.EncodeToString(edited),
		"not base64":    "!!!not-a-cursor!!!",
		"not json":      base64.RawURLEncoding.EncodeToString([]byte("hello")),
		"truncated":     c[:len(c)/2],
	}
	for name, bad := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := PaginateSlice("list_environments", nil, bad, cursorTestItems(MCPPageSize+5))
			if !errors.Is(err, ErrInvalidCursor) {
				t.Fatalf("got %v, want ErrInvalidCursor", err)
			}
		})
	}
}

func TestPaginateSliceCursorPastEndRejected(t *testing.T) {
	c := EncodeCursor("list_environments", nil, CursorState{Offset: 10})
	if _, err := PaginateSlice("list_environments", nil, c, cursorTestItems(3)); !errors.Is(err, ErrInvalidCursor) {
		t.Fatalf("got %v, want ErrInvalidCursor", err)
	}
	// A registry-shaped cursor is not valid for an unpaged read.
	c = EncodeCursor("list_environments", nil, CursorState{PageToken: "5"})
	if _, err := PaginateSlice("list_environments", nil, c, cursorTestItems(10)); !errors.Is(err, ErrInvalidCursor) {
		t.Fatalf("got %v, want ErrInvalidCursor", err)
	}
}

func TestPageInfoJSONFields(t *testing.T) {
	b, err := json.Marshal(PageInfo{More: true, NextCursor: "abc"})
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != `{"more":true,"next_cursor":"abc"}` {
		t.Fatalf("PageInfo JSON = %s", b)
	}
}
