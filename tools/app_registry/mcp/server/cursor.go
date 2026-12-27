package server

import (
	"context"
	"errors"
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

// EncodeCursor mints the opaque cursor for tool, bound to filters, that
// resumes at inner.
func EncodeCursor(tool string, filters any, inner CursorState) string {
	return ""
}

// DecodeCursor returns the state raw carries, or an ErrInvalidCursor error
// naming the mismatch when raw was minted by another tool or under other
// filters, or does not decode. An empty raw is the first page.
func DecodeCursor(raw, tool string, filters any) (CursorState, error) {
	return CursorState{}, errors.New("not implemented")
}

// RegistryFetch reads one registry page at pageToken with the given page
// size, returning its items and the registry's next_page_token.
type RegistryFetch[T any] func(ctx context.Context, pageToken string, pageSize int32) ([]T, string, error)

// PaginateRegistry serves one MCP page of a paged registry read, resuming
// at cursor and following registry page tokens until MCPPageSize items are
// collected or the registry has no more.
func PaginateRegistry[T any](ctx context.Context, tool string, filters any, cursor string, fetch RegistryFetch[T]) (Page[T], error) {
	return Page[T]{}, errors.New("not implemented")
}

// PaginateSlice serves one MCP page of an unpaged read the tool already
// holds in full, resuming at cursor's offset.
func PaginateSlice[T any](tool string, filters any, cursor string, items []T) (Page[T], error) {
	return Page[T]{}, errors.New("not implemented")
}
