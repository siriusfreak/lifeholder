// Package page reads the paging fields of list requests (AIP-158: int32 page_size, string
// page_token; lifeholder.common.v1 rules page_size and page_token) and writes the
// lifeholder.common.v1.PageInfo that ends a list response.
//
// Stability: experimental
package page

import commonv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/common/v1"

// Default and Max bound page_size: 0 means Default, Max is what the page_size rule allows.
const (
	Default = 50
	Max     = 200
)

// Size is the number of items to return for a requested page_size: Default for 0 (or less, which
// the rule rejects before), at most Max.
func Size(pageSize int32) int {
	switch {
	case pageSize <= 0:
		return Default
	case pageSize > Max:
		return Max
	}
	return int(pageSize)
}

// Info is the PageInfo of a page: next is the token of the next page ("" on the last), total the
// number of matches (0 when not counted), truncated whether a size ceiling cut the page short.
func Info(next string, total int, truncated bool) *commonv1.PageInfo {
	return &commonv1.PageInfo{NextPageToken: next, TotalSize: int32(min(total, 1<<31-1)), Truncated: truncated}
}
