package scope

import (
	"github.com/siriusfreak/lifeholder/sdk/apperr"
	commonv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/common/v1"
	"github.com/siriusfreak/lifeholder/sdk/protoconv"
)

// ListScopeFromProto is the list scope a module's ListScope type takes ("mine", "household",
// "all": the short names of lifeholder.common.v1.ListScope). The zero value is "", the list's own
// default. An unknown number is a FieldError without a path (enum.defined_only).
func ListScopeFromProto(v commonv1.ListScope) (string, error) {
	if v == commonv1.ListScope_LIST_SCOPE_UNSPECIFIED {
		return "", nil
	}
	s := protoconv.Short(v)
	if s == "" {
		return "", apperr.Field("", "enum.defined_only", "mine, household or all")
	}
	return s, nil
}

// ListScopeToProto is the ListScope of a module's list scope value; "" is the zero value.
func ListScopeToProto(s string) (commonv1.ListScope, bool) {
	if s == "" {
		return commonv1.ListScope_LIST_SCOPE_UNSPECIFIED, true
	}
	n, ok := protoconv.Parse(commonv1.ListScope(0).Descriptor(), s)
	return commonv1.ListScope(n), ok
}

// VisibilityToProto writes v for the API; an invalid v is the zero value.
func VisibilityToProto(v Visibility) commonv1.Visibility {
	switch v {
	case Private:
		return commonv1.Visibility_VISIBILITY_PRIVATE
	case Household:
		return commonv1.Visibility_VISIBILITY_HOUSEHOLD
	}
	return commonv1.Visibility_VISIBILITY_UNSPECIFIED
}

// VisibilityFromProto reads a visibility a request sets; the zero value and unknown numbers are a
// FieldError without a path.
func VisibilityFromProto(v commonv1.Visibility) (Visibility, error) {
	switch v {
	case commonv1.Visibility_VISIBILITY_PRIVATE:
		return Private, nil
	case commonv1.Visibility_VISIBILITY_HOUSEHOLD:
		return Household, nil
	}
	return "", apperr.Field("", "enum.defined_only", "private or household")
}
