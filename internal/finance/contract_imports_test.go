package finance

import (
	"bytes"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	financev1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/finance/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/finance/v1/financev1connect"
	commonv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/common/v1"
	"github.com/siriusfreak/lifeholder/sdk/history"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/rpc/rpctest"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// The contract of ImportService and BankService (S3.2): the REST preview and import take the file
// in their multipart form, the RPCs an upload of it (POST /api/finance/imports/uploads); the
// answers are the same.

// multipartDo posts a multipart form (the file and fields) to h as the web app does.
func multipartDo(t *testing.T, h http.Handler, target, filename, content string, fields map[string]string) (int, []byte) {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	for k, v := range fields {
		if err := mw.WriteField(k, v); err != nil {
			t.Fatal(err)
		}
	}
	fw, err := mw.CreateFormFile("file", filename)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = fw.Write([]byte(content))
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodPost, target, &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("Origin", rpctest.Origin)
	req.Header.Set(httpx.CSRFHeader, "1")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec.Code, rec.Body.Bytes()
}

// upload puts a file up for the RPCs and returns its UploadResult.
func (c *contract) upload(filename, content string) *commonv1.UploadResult {
	c.t.Helper()
	code, body := multipartDo(c.t, c.h, UploadPath, filename, content, nil)
	if code != http.StatusCreated {
		c.t.Fatalf("upload: %d %s", code, body)
	}
	var up commonv1.UploadResult
	if err := protojson.Unmarshal(body, &up); err != nil {
		c.t.Fatalf("upload: %v %s", err, body)
	}
	return &up
}

// sameUpload compares a REST multipart answer with an RPC answer (both must succeed alike, or fail
// with the same code).
func (c *contract) sameUpload(name, target, filename, content string, fields map[string]string, procedure string, req,
	resp proto.Message, sh shape) any {
	c.t.Helper()
	code, body := multipartDo(c.t, c.h, target, filename, content, fields)
	rc, reason := rpctest.Call(c.t, c.h, procedure, req, resp)
	if code/100 != 2 || rc != http.StatusOK {
		if code/100 == 2 || rc == http.StatusOK || rpctest.Problem(c.t, body) != reason {
			c.t.Errorf("%s: REST %d %s, RPC %d %q", name, code, body, rc, reason)
		}
		return nil
	}
	want := rpctest.REST(c.t, body)
	if sh.rest != nil {
		want = sh.rest(want)
	}
	if sh.wrap != "" {
		want = map[string]any{sh.wrap: want}
	}
	got := rpctest.RESTShapeMoney(c.t, resp)
	ignore := append(slices.Clone(sh.ignore), vocabKeys...)
	rpctest.Equal(c.t, name, normalize(want, ignore), normalize(got, ignore))
	return want
}

func TestContractImports(t *testing.T) {
	s := newSeed(t)
	s.srv.uploads = NewUploadStore(s.f.db, s.f.sealer, s.f.clock.Now)
	A, B := s.A, s.B
	c := newContract(t, s.srv, A)

	// Preview: nothing is stored, so both read the same file into the same answer.
	up := c.upload("umsatz.csv", ingCSV)
	if up.GetFilename() != "umsatz.csv" || up.GetSize() != int64(len(ingCSV)) || len(up.GetSha256()) != 64 {
		t.Fatalf("upload = %v", up)
	}
	c.sameUpload("PreviewImport", "/api/finance/imports/preview", "umsatz.csv", ingCSV, nil,
		financev1connect.ImportServicePreviewImportProcedure, &financev1.PreviewImportRequest{UploadId: up.GetId()},
		&financev1.PreviewImportResponse{}, shape{})
	// The same layout for giro's IBAN.
	giro, giroCSV := s.giro.ID.String(), strings.Replace(ingCSV, "DE12 5001 0517 0648 4898 90", "DE89 3704 0044 0532 0130 00", 1)
	got := c.sameUpload("PreviewImport into an account", "/api/finance/imports/preview", "giro.csv", giroCSV,
		map[string]string{"account_id": giro}, financev1connect.ImportServicePreviewImportProcedure,
		&financev1.PreviewImportRequest{UploadId: c.upload("giro.csv", giroCSV).GetId(), AccountId: &giro},
		&financev1.PreviewImportResponse{}, shape{})
	count(t, "PreviewImport rows", got, "rows", 2)
	c.sameUpload("PreviewImport unknown format", "/api/finance/imports/preview", "notes.txt", "nothing to see", nil,
		financev1connect.ImportServicePreviewImportProcedure,
		&financev1.PreviewImportRequest{UploadId: c.upload("notes.txt", "nothing to see").GetId()}, &financev1.PreviewImportResponse{}, shape{})

	// Commit: REST imports the file first (a new account); the same file again is the earlier import
	// through both, created false.
	code, body := multipartDo(t, c.h, "/api/finance/imports", "umsatz.csv", ingCSV, map[string]string{"visibility": "household"})
	if code != http.StatusCreated {
		t.Fatalf("import: %d %s", code, body)
	}
	c.sameUpload("CommitImport again", "/api/finance/imports", "umsatz.csv", ingCSV, map[string]string{"visibility": "household"},
		financev1connect.ImportServiceCommitImportProcedure, &financev1.CommitImportRequest{UploadId: up.GetId(),
			Visibility: commonv1.Visibility_VISIBILITY_HOUSEHOLD.Enum()}, &financev1.CommitImportResponse{},
		shape{rest: func(v any) any { return map[string]any{"import": v, "created": false} }})
	// The committed upload is gone.
	if rc, reason := rpctest.Call(t, c.h, financev1connect.ImportServiceCommitImportProcedure,
		&financev1.CommitImportRequest{UploadId: up.GetId()}, &financev1.CommitImportResponse{}); rc != http.StatusNotFound || reason != "not_found" {
		t.Errorf("CommitImport of a used upload: %d %q", rc, reason)
	}
	// A new file through RPC alone: created, with the rows the person left out.
	var resp financev1.CommitImportResponse
	if rc, reason := rpctest.Call(t, c.h, financev1connect.ImportServiceCommitImportProcedure, &financev1.CommitImportRequest{
		UploadId: c.upload("giro.csv", giroCSV).GetId(), AccountId: &giro, SkipRows: []int32{0}, SkipRowsSet: true}, &resp); rc != http.StatusOK ||
		!resp.GetCreated() || resp.GetImport().GetImported() != 1 {
		t.Fatalf("CommitImport new: %d %q %v", rc, reason, &resp)
	}
	for _, who := range []scope.Scope{A, B} {
		c.who = who
		c.same("ListImports", rest{"GET", "/api/finance/imports", ""}, financev1connect.ImportServiceListImportsProcedure,
			&financev1.ListImportsRequest{}, &financev1.ListImportsResponse{}, shape{wrap: "imports"})
	}

	// An upload is its uploader's: the spouse's call does not find it.
	c.who = A
	mine := c.upload("umsatz.csv", ingCSV)
	c.who = B
	if rc, reason := rpctest.Call(t, c.h, financev1connect.ImportServicePreviewImportProcedure,
		&financev1.PreviewImportRequest{UploadId: mine.GetId()}, &financev1.PreviewImportResponse{}); rc != http.StatusNotFound || reason != "not_found" {
		t.Errorf("PreviewImport of the spouse's upload: %d %q", rc, reason)
	}
	// An expired upload is unknown, and the uploader's next upload drops it.
	c.who = A
	s.f.clock.Advance(uploadTTL + 1)
	if rc, reason := rpctest.Call(t, c.h, financev1connect.ImportServicePreviewImportProcedure,
		&financev1.PreviewImportRequest{UploadId: mine.GetId()}, &financev1.PreviewImportResponse{}); rc != http.StatusNotFound || reason != "not_found" {
		t.Errorf("PreviewImport of an expired upload: %d %q", rc, reason)
	}
	c.upload("umsatz.csv", ingCSV)
	if n := s.f.countRows(t, A, `SELECT count(*) FROM finance_import_uploads WHERE id = $1`, mine.GetId()); n != 0 {
		t.Errorf("expired upload kept: %d", n)
	}
	// Refusals of the upload itself are the REST import's problems.
	if code, body := multipartDo(t, c.h, UploadPath, "leer.csv", "", nil); code != http.StatusBadRequest || rpctest.Problem(t, body) != "bad_request" {
		t.Errorf("empty upload: %d %s", code, body)
	}
	big := strings.Repeat("x", int(s.f.svc.MaxUploadBytes())+1)
	if code, body := multipartDo(t, c.h, UploadPath, "gross.csv", big, nil); code != http.StatusRequestEntityTooLarge ||
		rpctest.Problem(t, body) != "too_large" {
		t.Errorf("large upload: %d %.200s", code, body)
	}
}

func TestContractBank(t *testing.T) {
	s := newSeed(t)
	A, B := s.A, s.B
	c := newContract(t, s.srv, A)
	for _, who := range []scope.Scope{A, B} {
		c.who = who
		c.same("GetBankStatus", rest{"GET", "/api/finance/bank/status", ""}, financev1connect.BankServiceGetBankStatusProcedure,
			&financev1.GetBankStatusRequest{}, &financev1.GetBankStatusResponse{}, shape{})
		c.same("ListBanks", rest{"GET", "/api/finance/bank/aspsps", ""}, financev1connect.BankServiceListBanksProcedure,
			&financev1.ListBanksRequest{}, &financev1.ListBanksResponse{}, shape{wrap: "banks"})
	}
	c.who = A
	s.f.provider.aspsps = []ASPSP{{Name: "Beispielbank Direkt", Country: "AT", Logo: "https://bank.example/direct.png", Beta: true,
		Credentials: []Credential{{Name: "userId", Title: "Login", Required: true, Template: "^.+$"}}}}
	c.same("ListBanks AT", rest{"GET", "/api/finance/bank/aspsps?country=AT", ""}, financev1connect.BankServiceListBanksProcedure,
		&financev1.ListBanksRequest{Country: proto.String("AT")}, &financev1.ListBanksResponse{}, shape{wrap: "banks"})
	s.f.provider.aspsps = nil
	// Each start is a new attempt: the answers differ in the attempt alone.
	c.same("StartBankLink", rest{"POST", "/api/finance/bank/links", `{"bank_name":"Musterbank"}`}, financev1connect.BankServiceStartBankLinkProcedure,
		&financev1.StartBankLinkRequest{BankName: "Musterbank"}, &financev1.StartBankLinkResponse{}, shape{ignore: []string{"attempt_id", "url"}})
	c.same("GetBankStatus after links", rest{"GET", "/api/finance/bank/status", ""}, financev1connect.BankServiceGetBankStatusProcedure,
		&financev1.GetBankStatusRequest{}, &financev1.GetBankStatusResponse{}, shape{})
	missing := uuid.New()
	c.fails("DeleteBankConnection", "not_found", rest{"DELETE", path("/api/finance/bank/connections/%s", missing), ""},
		financev1connect.BankServiceDeleteBankConnectionProcedure, &financev1.DeleteBankConnectionRequest{Id: missing.String()},
		&financev1.DeleteBankConnectionResponse{})

	// Without Enable Banking both say so.
	s.srv.bank = NewBank(s.f.db, s.f.svc, nil, s.f.sealer, s.f.jobs, s.f.clock, BankConfig{}, discard)
	c.fails("StartBankLink not configured", "bank_not_configured", rest{"POST", "/api/finance/bank/links", `{"bank_name":"Musterbank"}`},
		financev1connect.BankServiceStartBankLinkProcedure, &financev1.StartBankLinkRequest{BankName: "Musterbank"}, &financev1.StartBankLinkResponse{})
}

// TestContractValidationMore: protovalidate refuses these before a use case runs (invalid_argument),
// where the REST handlers check by hand.
func TestContractValidationMore(t *testing.T) {
	s := newSeed(t)
	c := newContract(t, s.srv, s.A)
	six := []string{uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()}
	for _, tc := range []struct {
		name      string
		procedure string
		req       proto.Message
		resp      proto.Message
	}{
		{"receipt ids", financev1connect.ReceiptServiceListReceiptsProcedure, &financev1.ListReceiptsRequest{Ids: []string{"nope"}},
			&financev1.ListReceiptsResponse{}},
		{"match count", financev1connect.ReceiptServiceMatchReceiptProcedure, &financev1.MatchReceiptRequest{Id: uuid.NewString(),
			TransactionIds: six}, &financev1.MatchReceiptResponse{}},
		{"paid method", financev1connect.ReceiptServiceMarkReceiptPaidOtherProcedure, &financev1.MarkReceiptPaidOtherRequest{
			Id: uuid.NewString()}, &financev1.MarkReceiptPaidOtherResponse{}},
		{"link kind", financev1connect.LinkServiceConfirmLinkProcedure, &financev1.ConfirmLinkRequest{AId: uuid.NewString(),
			BId: uuid.NewString()}, &financev1.ConfirmLinkResponse{}},
		{"story amount", financev1connect.StoryServiceSetStoryExpectationProcedure, &financev1.SetStoryExpectationRequest{
			Id: uuid.NewString(), Kind: financev1.ExpectationKind_EXPECTATION_KIND_OWED, Amount: proto.String("-5")},
			&financev1.SetStoryExpectationResponse{}},
		{"story kind share", financev1connect.StoryServiceClearStoryExpectationProcedure, &financev1.ClearStoryExpectationRequest{
			Id: uuid.NewString(), Kind: financev1.ExpectationKind_EXPECTATION_KIND_SHARE}, &financev1.ClearStoryExpectationResponse{}},
		{"person name", financev1connect.StoryServiceNamePersonProcedure, &financev1.NamePersonRequest{TxId: uuid.NewString(),
			Name: strings.Repeat("a", 81)}, &financev1.NamePersonResponse{}},
		{"upload id", financev1connect.ImportServicePreviewImportProcedure, &financev1.PreviewImportRequest{UploadId: "nope"},
			&financev1.PreviewImportResponse{}},
		{"skip rows", financev1connect.ImportServiceCommitImportProcedure, &financev1.CommitImportRequest{UploadId: uuid.NewString(),
			SkipRows: []int32{-1}}, &financev1.CommitImportResponse{}},
		{"country", financev1connect.BankServiceListBanksProcedure, &financev1.ListBanksRequest{Country: proto.String("de")},
			&financev1.ListBanksResponse{}},
		{"bank name", financev1connect.BankServiceStartBankLinkProcedure, &financev1.StartBankLinkRequest{}, &financev1.StartBankLinkResponse{}},
	} {
		if rc, reason := rpctest.Call(t, c.h, tc.procedure, tc.req, tc.resp); rc != http.StatusBadRequest || reason != "invalid_argument" {
			t.Errorf("%s: RPC %d %q, want 400 invalid_argument", tc.name, rc, reason)
		}
	}
	if k := RPCHistoryKinds()[financev1connect.ImportServiceCommitImportProcedure]; k != history.Import {
		t.Errorf("CommitImport's history kind = %q", k)
	}
}
