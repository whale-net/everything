package server

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
)

// MCPPageSize is how many items every list and history tool returns per
// response; the registry is asked for the same page size.
const MCPPageSize = 50

// ErrInvalidCursor wraps every cursor rejection: malformed, tampered, or
// minted by another tool or under other filters.
var ErrInvalidCursor = errors.New("invalid cursor")

// PageInfo is the paging block every list and history tool returns.
// NextCursor is empty exactly when More is false.
type PageInfo struct {
	More       bool   `json:"more"`
	NextCursor string `json:"next_cursor"`
}

// Page is one response's worth of items plus its PageInfo.
type Page[T any] struct {
	Items []T
	PageInfo
}

// CursorState is the position a cursor resumes from: the registry page
// token that fetched the current registry page (empty for the first page
// or an unpaged read) and the offset of the next item within that page or
// slice.
type CursorState struct {
	PageToken string `json:"t,omitempty"`
	Offset    int    `json:"o,omitempty"`
}

// cursorVersion is bumped whenever the encoded payload changes shape.
const cursorVersion = 1

// cursorPayload is the JSON a cursor base64url-encodes. Sum detects edits.
type cursorPayload struct {
	Version int    `json:"v"`
	Tool    string `json:"tool"`
	Filters string `json:"f"`
	CursorState
	Sum string `json:"c"`
}

// filtersHash is a stable hash of filters: JSON round-tripped through a
// generic value so struct field order and map key order do not matter.
func filtersHash(filters any) string {
	raw, err := json.Marshal(filters)
	if err != nil {
		raw = []byte(fmt.Sprintf("%#v", filters))
	} else {
		var generic any
		if json.Unmarshal(raw, &generic) == nil {
			if canon, err := json.Marshal(generic); err == nil {
				raw = canon
			}
		}
	}
	h := sha256.Sum256(raw)
	return hex.EncodeToString(h[:12])
}

func cursorSum(p cursorPayload) string {
	h := sha256.Sum256([]byte(strconv.Itoa(p.Version) + "\x00" + p.Tool + "\x00" + p.Filters +
		"\x00" + p.PageToken + "\x00" + strconv.Itoa(p.Offset)))
	return hex.EncodeToString(h[:8])
}

// EncodeCursor mints the opaque cursor for tool, bound to filters, that
// resumes at inner.
func EncodeCursor(tool string, filters any, inner CursorState) string {
	p := cursorPayload{Version: cursorVersion, Tool: tool, Filters: filtersHash(filters), CursorState: inner}
	p.Sum = cursorSum(p)
	raw, _ := json.Marshal(p)
	return base64.RawURLEncoding.EncodeToString(raw)
}

// DecodeCursor returns the state raw carries, or an ErrInvalidCursor error
// naming the mismatch when raw was minted by another tool or under other
// filters, or does not decode. An empty raw is the first page.
func DecodeCursor(raw, tool string, filters any) (CursorState, error) {
	if raw == "" {
		return CursorState{}, nil
	}
	b, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return CursorState{}, fmt.Errorf("%w: not a cursor this server issued", ErrInvalidCursor)
	}
	var p cursorPayload
	if err := json.Unmarshal(b, &p); err != nil {
		return CursorState{}, fmt.Errorf("%w: not a cursor this server issued", ErrInvalidCursor)
	}
	switch {
	case p.Version != cursorVersion || p.Sum != cursorSum(p):
		return CursorState{}, fmt.Errorf("%w: cursor is corrupted or was edited", ErrInvalidCursor)
	case p.Tool != tool:
		return CursorState{}, fmt.Errorf("%w: cursor was issued by tool %q, not %q", ErrInvalidCursor, p.Tool, tool)
	case p.Filters != filtersHash(filters):
		return CursorState{}, fmt.Errorf("%w: cursor was issued for different filters; repeat the original filters or start without a cursor", ErrInvalidCursor)
	case p.Offset < 0:
		return CursorState{}, fmt.Errorf("%w: negative offset", ErrInvalidCursor)
	}
	return p.CursorState, nil
}

// RegistryFetch reads one registry page at pageToken with the given page
// size, returning its items and the registry's next_page_token.
type RegistryFetch[T any] func(ctx context.Context, pageToken string, pageSize int32) ([]T, string, error)

// PaginateRegistry serves one MCP page of a paged registry read, resuming
// at cursor and following registry page tokens until MCPPageSize items are
// collected or the registry has no more.
func PaginateRegistry[T any](ctx context.Context, tool string, filters any, cursor string, fetch RegistryFetch[T]) (Page[T], error) {
	st, err := DecodeCursor(cursor, tool, filters)
	if err != nil {
		return Page[T]{}, err
	}
	token, off := st.PageToken, st.Offset
	items := make([]T, 0, MCPPageSize)
	for {
		batch, next, err := fetch(ctx, token, MCPPageSize)
		if err != nil {
			return Page[T]{}, err
		}
		if off > len(batch) {
			return Page[T]{}, fmt.Errorf("%w: cursor points past the end of its page", ErrInvalidCursor)
		}
		take := min(MCPPageSize-len(items), len(batch)-off)
		items = append(items, batch[off:off+take]...)
		if off+take < len(batch) {
			// Page full partway through this registry page: resume inside it.
			return Page[T]{Items: items, PageInfo: PageInfo{More: true,
				NextCursor: EncodeCursor(tool, filters, CursorState{PageToken: token, Offset: off + take})}}, nil
		}
		if next == "" {
			return Page[T]{Items: items}, nil
		}
		if next == token {
			return Page[T]{}, fmt.Errorf("registry returned the same page token %q twice", next)
		}
		if len(items) == MCPPageSize {
			return Page[T]{Items: items, PageInfo: PageInfo{More: true,
				NextCursor: EncodeCursor(tool, filters, CursorState{PageToken: next})}}, nil
		}
		token, off = next, 0
	}
}

// PaginateSlice serves one MCP page of an unpaged read the tool already
// holds in full, resuming at cursor's offset.
func PaginateSlice[T any](tool string, filters any, cursor string, items []T) (Page[T], error) {
	st, err := DecodeCursor(cursor, tool, filters)
	if err != nil {
		return Page[T]{}, err
	}
	if st.PageToken != "" || st.Offset > len(items) {
		return Page[T]{}, fmt.Errorf("%w: cursor does not match this result set", ErrInvalidCursor)
	}
	end := min(st.Offset+MCPPageSize, len(items))
	page := Page[T]{Items: append([]T{}, items[st.Offset:end]...)}
	if end < len(items) {
		page.More = true
		page.NextCursor = EncodeCursor(tool, filters, CursorState{Offset: end})
	}
	return page, nil
}
