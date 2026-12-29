package documents

import (
	"context"
	"testing"

	"connectrpc.com/connect/v2"
	"github.com/google/uuid"

	documentsv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/documents/v1"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// A server built over use cases without the bulk edit answers unimplemented instead of panicking.
func TestBulkUpdateWithoutBulkUseCases(t *testing.T) {
	ctx := scope.With(context.Background(), scope.Scope{UserID: uuid.New(), HouseholdID: uuid.New()})
	_, err := (&RPCServer{}).BulkUpdateDocuments(ctx, &documentsv1.BulkUpdateDocumentsRequest{Ids: []string{uuid.NewString()}})
	if connect.CodeOf(err) != connect.CodeUnimplemented {
		t.Fatalf("err = %v", err)
	}
}
