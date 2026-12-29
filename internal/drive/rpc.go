package drive

import (
	"context"
	"errors"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/types/known/timestamppb"

	drivev1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/drive/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/drive/v1/drivev1connect"
	"github.com/siriusfreak/lifeholder/sdk/apperr"
	"github.com/siriusfreak/lifeholder/sdk/protoconv"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// RPCServer is lifeholder.drive.v1.DriveService for the web app (ARCH-V2 §7.3, Этап 6) over the
// same use cases as the REST Server, which stays until the web app has moved over. Request shapes
// are protovalidate's; errors carry the codes of REST's problems.
type RPCServer struct{ uc UseCases }

var _ drivev1connect.DriveServiceHandler = (*RPCServer)(nil)

// NewRPCServer builds the Connect adapter.
func NewRPCServer(uc UseCases) *RPCServer { return &RPCServer{uc: uc} }

// Register adds DriveService to server.
func (s *RPCServer) Register(server *connect.Server) {
	drivev1connect.RegisterDriveServiceHandler(server, s)
}

// rpcError gives a use case's error the catalogue code REST's problem answers with.
func rpcError(err error) error {
	var ae *apperr.Error
	var fe *apperr.FieldError
	if err == nil || errors.As(err, &ae) || errors.As(err, &fe) {
		return err
	}
	_, body, ok := problem(err)
	if !ok || body.Code == nil {
		return err
	}
	spec, ok := apperr.ByReason(*body.Code)
	if !ok {
		return err
	}
	msg := ""
	if body.Detail != nil {
		msg = *body.Detail
	}
	return apperr.New(spec.Code, msg).WithCause(err)
}

// call runs fn in the caller's scope and maps its error.
func call[R any](ctx context.Context, fn func(sc scope.Scope) (R, error)) (R, error) {
	sc, err := scope.Require(ctx)
	if err == nil {
		var r R
		if r, err = fn(sc); err == nil {
			return r, nil
		}
	}
	var zero R
	return zero, rpcError(err)
}

func settingsToProto(st Settings) *drivev1.DriveSettings {
	out := &drivev1.DriveSettings{Configured: st.Configured, Enabled: st.Enabled, FolderName: st.FolderName,
		DefaultVisibility: scope.VisibilityToProto(st.DefaultVisibility), Status: protoconv.Of[drivev1.SyncStatus](string(st.Status)),
		ImportedCount: int32(st.ImportedCount), Connection: protoconv.Of[drivev1.Connection](string(st.Connection))}
	if st.FolderID != "" {
		out.FolderId = &st.FolderID
	}
	if st.LastError != "" {
		out.LastError = &st.LastError
	}
	if st.LastSyncAt != nil {
		out.LastSyncAt = timestamppb.New(*st.LastSyncAt)
	}
	return out
}

func importToProto(it Import) *drivev1.DriveImport {
	out := &drivev1.DriveImport{Id: it.ID.String(), Name: it.Name, MimeType: it.MIMEType, SizeBytes: it.SizeBytes,
		Status: protoconv.Of[drivev1.DriveImportStatus](it.Status), ImportedAt: timestamppb.New(it.ImportedAt)}
	if it.SkipReason != "" {
		r := protoconv.Of[drivev1.DriveImportSkipReason](it.SkipReason)
		out.SkipReason = &r
	}
	if it.DocumentID != nil {
		id := it.DocumentID.String()
		out.DocumentId = &id
	}
	return out
}

// GetDriveSettings implements drivev1connect.DriveServiceHandler.
func (s *RPCServer) GetDriveSettings(ctx context.Context, _ *drivev1.GetDriveSettingsRequest) (*drivev1.GetDriveSettingsResponse, error) {
	return call(ctx, func(sc scope.Scope) (*drivev1.GetDriveSettingsResponse, error) {
		st, err := s.uc.Settings(ctx, sc)
		if err != nil {
			return nil, err
		}
		return &drivev1.GetDriveSettingsResponse{Settings: settingsToProto(st)}, nil
	})
}

// SaveDriveSettings implements drivev1connect.DriveServiceHandler.
func (s *RPCServer) SaveDriveSettings(ctx context.Context, req *drivev1.SaveDriveSettingsRequest) (*drivev1.SaveDriveSettingsResponse, error) {
	return call(ctx, func(sc scope.Scope) (*drivev1.SaveDriveSettingsResponse, error) {
		v, err := scope.VisibilityFromProto(req.GetDefaultVisibility())
		if err != nil {
			return nil, apperr.Under("default_visibility", err)
		}
		st, err := s.uc.SaveSettings(ctx, sc, SettingsInput{Enabled: req.GetEnabled(), FolderName: req.GetFolderName(), DefaultVisibility: v})
		if err != nil {
			return nil, err
		}
		return &drivev1.SaveDriveSettingsResponse{Settings: settingsToProto(st)}, nil
	})
}

// SyncDrive implements drivev1connect.DriveServiceHandler.
func (s *RPCServer) SyncDrive(ctx context.Context, _ *drivev1.SyncDriveRequest) (*drivev1.SyncDriveResponse, error) {
	return call(ctx, func(sc scope.Scope) (*drivev1.SyncDriveResponse, error) {
		return &drivev1.SyncDriveResponse{}, s.uc.RequestSync(ctx, sc)
	})
}

// ListDriveImports implements drivev1connect.DriveServiceHandler.
func (s *RPCServer) ListDriveImports(ctx context.Context, req *drivev1.ListDriveImportsRequest) (*drivev1.ListDriveImportsResponse, error) {
	return call(ctx, func(sc scope.Scope) (*drivev1.ListDriveImportsResponse, error) {
		items, err := s.uc.Imports(ctx, sc, int(req.GetLimit()))
		if err != nil {
			return nil, err
		}
		out := &drivev1.ListDriveImportsResponse{Items: make([]*drivev1.DriveImport, len(items))}
		for i, it := range items {
			out.Items[i] = importToProto(it)
		}
		return out, nil
	})
}
