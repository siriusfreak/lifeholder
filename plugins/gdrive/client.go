package gdrive

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"golang.org/x/oauth2"
	driveapi "google.golang.org/api/drive/v3"
	"google.golang.org/api/googleapi"
	"google.golang.org/api/option"

	"github.com/siriusfreak/lifeholder/sdk/jobs"
	drive "github.com/siriusfreak/lifeholder/sdk/ports/drive"
)

// Factory builds clients over google.golang.org/api/drive/v3 (drive.ClientFactory).
type Factory struct {
	// HTTPClient is the traced base client; the oauth2 transport wraps its transport.
	HTTPClient *http.Client
	// BaseURL overrides the API endpoint (tests); "" = Google.
	BaseURL string
}

// Client implements drive.ClientFactory.
func (f Factory) Client(ctx context.Context, ts oauth2.TokenSource) (drive.Client, error) {
	base := f.HTTPClient
	if base == nil {
		base = &http.Client{Timeout: time.Minute}
	}
	hc := &http.Client{Timeout: base.Timeout, Transport: &oauth2.Transport{Source: ts, Base: base.Transport}}
	opts := []option.ClientOption{option.WithHTTPClient(hc)}
	if f.BaseURL != "" {
		opts = append(opts, option.WithEndpoint(strings.TrimSuffix(f.BaseURL, "/")+"/"))
	}
	svc, err := driveapi.NewService(ctx, opts...)
	if err != nil {
		return nil, fmt.Errorf("drive: client: %w", err)
	}
	return &googleClient{svc: svc}, nil
}

type googleClient struct{ svc *driveapi.Service }

const fileFields = "id,name,mimeType,md5Checksum,size,modifiedTime,parents,trashed"

const folderMIME = drive.FolderMIME

// quote escapes a value for a Drive query string literal.
func quote(s string) string {
	return "'" + strings.ReplaceAll(strings.ReplaceAll(s, `\`, `\\`), `'`, `\'`) + "'"
}

func (c *googleClient) FindFolder(ctx context.Context, name string) (string, error) {
	res, err := c.svc.Files.List().Context(ctx).Spaces("drive").PageSize(1).OrderBy("modifiedTime desc").
		Q(fmt.Sprintf("name = %s and mimeType = '%s' and trashed = false", quote(name), folderMIME)).
		Fields("files(id)").Do()
	if err != nil {
		return "", mapError(err)
	}
	if len(res.Files) == 0 {
		return "", drive.ErrFolderNotFound
	}
	return res.Files[0].Id, nil
}

func (c *googleClient) StartPageToken(ctx context.Context) (string, error) {
	res, err := c.svc.Changes.GetStartPageToken().Context(ctx).Do()
	if err != nil {
		return "", mapError(err)
	}
	return res.StartPageToken, nil
}

func (c *googleClient) Changes(ctx context.Context, pageToken string) ([]drive.File, string, string, error) {
	res, err := c.svc.Changes.List(pageToken).Context(ctx).Spaces("drive").PageSize(200).IncludeRemoved(false).
		Fields("nextPageToken,newStartPageToken,changes(changeType,removed,file(" + fileFields + "))").Do()
	if err != nil {
		var gerr *googleapi.Error
		if errors.As(err, &gerr) && (gerr.Code == http.StatusBadRequest || gerr.Code == http.StatusNotFound || gerr.Code == http.StatusGone) {
			return nil, "", "", drive.ErrInvalidPageToken
		}
		return nil, "", "", mapError(err)
	}
	var out []drive.File
	for _, ch := range res.Changes {
		if ch.Removed || ch.File == nil || (ch.ChangeType != "" && ch.ChangeType != "file") {
			continue
		}
		out = append(out, toFile(ch.File))
	}
	return out, res.NextPageToken, res.NewStartPageToken, nil
}

func (c *googleClient) ListFolder(ctx context.Context, folderID string, since time.Time, pageToken string) ([]drive.File, string, error) {
	q := fmt.Sprintf("%s in parents and trashed = false and mimeType != '%s'", quote(folderID), folderMIME)
	if !since.IsZero() {
		q += " and modifiedTime > " + quote(since.UTC().Format(time.RFC3339))
	}
	call := c.svc.Files.List().Context(ctx).Spaces("drive").PageSize(200).OrderBy("modifiedTime").Q(q).
		Fields("nextPageToken,files(" + fileFields + ")")
	if pageToken != "" {
		call = call.PageToken(pageToken)
	}
	res, err := call.Do()
	if err != nil {
		return nil, "", mapError(err)
	}
	out := make([]drive.File, 0, len(res.Files))
	for _, f := range res.Files {
		out = append(out, toFile(f))
	}
	return out, res.NextPageToken, nil
}

func (c *googleClient) Download(ctx context.Context, fileID string, limit int64) ([]byte, error) {
	resp, err := c.svc.Files.Get(fileID).Context(ctx).Download()
	if err != nil {
		return nil, mapError(err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, fmt.Errorf("drive: download: %w", err)
	}
	if int64(len(data)) > limit {
		return nil, drive.ErrDownloadTooLarge
	}
	return data, nil
}

func toFile(f *driveapi.File) drive.File {
	out := drive.File{ID: f.Id, Name: f.Name, MIMEType: f.MimeType, MD5: strings.ToLower(f.Md5Checksum), Size: f.Size,
		Parents: f.Parents, Trashed: f.Trashed}
	if t, err := time.Parse(time.RFC3339, f.ModifiedTime); err == nil {
		out.ModifiedTime = t
	}
	return out
}

// mapError turns API and token errors into the package's sentinels; anything else is wrapped
// without the URL (it carries file ids only, but keep job errors content-free).
func mapError(err error) error {
	switch {
	case errors.Is(err, drive.ErrNeedsReauth):
		return drive.ErrNeedsReauth
	case errors.Is(err, drive.ErrNotConnected):
		return drive.ErrNotConnected
	}
	var rerr *oauth2.RetrieveError
	if errors.As(err, &rerr) && rerr.ErrorCode == "invalid_grant" {
		return drive.ErrNeedsReauth
	}
	var gerr *googleapi.Error
	if errors.As(err, &gerr) {
		switch {
		case gerr.Code == http.StatusTooManyRequests || (gerr.Code == http.StatusForbidden && rateLimited(gerr)):
			return &jobs.RateLimitError{Service: "google_drive", RetryAfter: jobs.ParseRetryAfter(gerr.Header.Get("Retry-After"), time.Now())}
		case gerr.Code == http.StatusUnauthorized:
			return drive.ErrNeedsReauth
		case gerr.Code == http.StatusForbidden:
			return drive.ErrNotConnected
		}
		return fmt.Errorf("drive: api status %d", gerr.Code)
	}
	return fmt.Errorf("drive: api: %w", err)
}

func rateLimited(gerr *googleapi.Error) bool {
	for _, e := range gerr.Errors {
		if e.Reason == "rateLimitExceeded" || e.Reason == "userRateLimitExceeded" {
			return true
		}
	}
	return false
}
