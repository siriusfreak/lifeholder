package documents

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"image"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	documentsv1 "github.com/siriusfreak/lifeholder/gen/go/lifeholder/documents/v1"
	"github.com/siriusfreak/lifeholder/gen/go/lifeholder/documents/v1/documentsv1connect"
	"github.com/siriusfreak/lifeholder/internal/documents/pdfops/pdftest"
	commonv1 "github.com/siriusfreak/lifeholder/sdk/gen/go/lifeholder/common/v1"
	"github.com/siriusfreak/lifeholder/sdk/httpx"
	"github.com/siriusfreak/lifeholder/sdk/refs"
	"github.com/siriusfreak/lifeholder/sdk/rpc"
	"github.com/siriusfreak/lifeholder/sdk/rpc/rpctest"
	"github.com/siriusfreak/lifeholder/sdk/scope"
)

// vocabKeys are the RPC's vocabulary keys next to the source enums (ADR 0002 §4), which the REST
// twin does not have; vocab_test.go checks them.
var vocabKeys = []string{"source_key", "source_keys"}

// The contract between /api/documents and lifeholder.documents.v1.DocumentService (ARCH-V2 §7.2):
// a household with Anna's private invoice and its scanned copy (with a GiroCode), her shared lease
// and its newer version, a private and a shared mail-derived letter, a duplex scanner stack, a
// stored PDF password and scans for the page work; Boris's private doctor's letter, shared car
// insurance and private mail-derived letter. Every read through both APIs as Anna and as Boris
// (each list filter and page 2, the facets, every document with its related records, versions and
// lineage), every change through both, the answers in the REST shape (Money as its amount; the
// RPC's content_url is not in REST's answer) and refusals by their code.
//
// A document has its owner and visibility exactly as in REST: neither API lists, counts, shows or
// changes a private document of the other member, a mail-derived one included, and the spouse
// sees neither the owner's passwords, page proposals and duplex pairs nor a shared mail-derived
// document's source email.

func op(method, target, body, procedure string, req, resp proto.Message) rpctest.Op {
	return rpctest.Op{Method: method, Target: target, Body: body, Procedure: procedure, Req: req, Resp: resp}
}

// paged moves REST's next_cursor and total into the PageInfo.
func paged(v any) any {
	m := v.(map[string]any)
	pg := map[string]any{"next_page_token": "", "total_size": m["total"], "truncated": false}
	if n, ok := m["next_cursor"].(string); ok {
		pg["next_page_token"] = n
	}
	delete(m, "next_cursor")
	delete(m, "total")
	m["page"] = pg
	return m
}

// mailSource relates a mail-derived document to its email for the mailbox owner only (the mail
// module does so by RLS on the emails).
type mailSource struct{}

func (mailSource) RelatedTo(ctx context.Context, tx pgx.Tx, d RelatedDoc) ([]RelatedKey, error) {
	if d.Source != SourceGmail {
		return nil, nil
	}
	var me uuid.UUID
	if err := tx.QueryRow(ctx, `SELECT lh_user_id()`).Scan(&me); err != nil || me != d.OwnerID {
		return nil, err
	}
	return []RelatedKey{{Kind: "email", ID: uuid.NewSHA1(uuid.NameSpaceURL, []byte(d.SourceRef)), Role: "source"}}, nil
}

type mailRefs struct{}

func (mailRefs) Kinds() []string { return []string{"email"} }

func (mailRefs) Resolve(_ context.Context, _ pgx.Tx, keys []refs.Key) ([]refs.Ref, error) {
	out := make([]refs.Ref, len(keys))
	for i, k := range keys {
		out[i] = refs.Ref{Kind: k.Kind, ID: k.ID, Title: "Mail " + k.ID.String()[:8], URL: "/inbox?open=email:" + k.ID.String(),
			Visibility: scope.Private}
	}
	return out, nil
}

func contractExtraction(docType, issuer, date, total, tax string) string {
	return fmt.Sprintf(`{"doc_type":%q,"language":"de","title":"%s %s","issuer":{"name":%q,"vat_id":null},"date":%q,
		"amounts":{"total":%q,"currency":"EUR","vat":[]},"line_items":[],"tax_relevance":{"category":%q,"person":"joint","year":2026},
		"full_text":"Muster Text für %s","summary":"%s vom %s."}`, docType, issuer, date, issuer, date, total, tax, issuer, issuer, date)
}

func TestContractDocuments(t *testing.T) {
	f := newDuplexFixture(t)
	ctx := context.Background()
	a, b := f.hh.A, f.hh.B
	berlin, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Fatal(err)
	}
	f.svc = NewService(f.db, f.blobs, f.outbox, f.jobs, ServiceConfig{MaxUploadBytes: 20 << 20, Derived: []Derived{f.derived},
		Related: []RelatedSource{mailSource{}}, Refs: mailRefs{}, paper: f.kit, Location: berlin}, discard)
	up := func(s scope.Scope, name string, data []byte, v scope.Visibility, src Source, ref string) Document {
		t.Helper()
		d, created, err := f.svc.Upload(ctx, s, UploadInput{Filename: name, Data: data, Visibility: v, Source: src, SourceRef: ref})
		if err != nil || !created {
			t.Fatalf("upload %s: %v", name, err)
		}
		return d
	}
	extract := func(s scope.Scope, id uuid.UUID, docType, js string) {
		t.Helper()
		f.db.MustExec(t, s, `UPDATE documents SET status = 'extracted', extracted = $2::jsonb, doc_type = $3,
			extraction_provider = 'anthropic', extraction_model = 'm', extracted_at = now() WHERE id = $1`, id, js, docType)
	}
	scan := func(seed uint64, pages int) []byte {
		imgs := make([]image.Image, pages)
		for i := range imgs {
			imgs[i] = pdftest.Letter(seed*10+uint64(i), 3+i)
		}
		return pdftest.Scan(t, imgs...)
	}

	// Anna's papers.
	inv := up(a, "rechnung.pdf", uniquePDF(), scope.Private, SourceUpload, "")
	extract(a, inv.ID, "invoice", contractExtraction("invoice", "Kontor Nord GmbH", "2026-10-05", "119.00", "work_equipment"))
	f.db.MustExec(t, a, `UPDATE documents SET epc = $2::jsonb WHERE id = $1`, inv.ID,
		`{"version":"002","name":"Kontor Nord GmbH","iban":"DE02120300000000202051","amount":"119","purpose":"","text":"RE 4711","page":1,"found_in":"vector"}`)
	invCopy := up(a, "scan_rechnung.pdf", uniquePDF(), scope.Private, SourceDrive, "drive-1")
	extract(a, invCopy.ID, "invoice", contractExtraction("invoice", "Kontor Nord GmbH", "2026-10-05", "119.00", "work_equipment"))
	lease := up(a, "mietvertrag.pdf", uniquePDF(), scope.Household, SourceUpload, "")
	extract(a, lease.ID, "contract", contractExtraction("contract", "Muster Hausverwaltung", "2024-01-01", "950.00", "none"))
	f.db.MustExec(t, a, `UPDATE documents SET original_location = 'Ordner Wohnung' WHERE id = $1`, lease.ID)
	lease2 := up(a, "mietvertrag_2026.pdf", uniquePDF(), scope.Household, SourceUpload, "")
	extract(a, lease2.ID, "contract", contractExtraction("contract", "Muster Hausverwaltung", "2026-01-01", "990.00", "none"))
	if _, err := f.svc.SetSupersedes(ctx, a, lease2.ID, &lease.ID); err != nil {
		t.Fatal(err)
	}
	letter := up(a, "auskunft.pdf", uniquePDF(), scope.Private, SourceGmail, "msg-a1")
	extract(a, letter.ID, "bank_letter", contractExtraction("bank_letter", "Auskunftei Muster", "2026-09-12", "0.00", "none"))
	mailInv := up(a, "rechnung_mail.pdf", uniquePDF(), scope.Household, SourceGmail, "msg-a2")
	extract(a, mailInv.ID, "invoice", contractExtraction("invoice", "Muster Versand", "2026-11-02", "42.50", "none"))
	plain := up(a, "notiz.pdf", uniquePDF(), scope.Private, SourceUpload, "")
	st := newStack(11, true, false, true)
	fronts := f.scan(t, a, scanName(0), st.frontsPDF(t), scope.Private)
	backs := f.scan(t, a, scanName(time.Minute), st.backsPDF(t, true), scope.Private)
	f.pages(t, a, fronts.ID)
	f.pages(t, a, backs.ID)
	f.detect(t, a, backs.ID)
	stack := up(a, "stapel.pdf", scan(1, 4), scope.Private, SourceUpload, "")
	stack2 := up(a, "stapel2.pdf", scan(2, 4), scope.Private, SourceUpload, "")
	stack3 := up(a, "stapel3.pdf", scan(3, 2), scope.Private, SourceUpload, "")
	for _, d := range []Document{stack, stack2, stack3} {
		prop, _ := json.Marshal(PageProposal{Pages: 4, Parts: []PagePart{{Pages: []int{1, 2}, Title: "Brief eins", Sender: "Muster GmbH"},
			{Pages: []int{3, 4}, Title: "Brief zwei"}}, Blank: []int{}, Drop: []int{}, Source: "llm", Provider: "anthropic", Model: "m",
			CreatedAt: time.Date(2026, 11, 20, 8, 0, 0, 0, time.UTC)})
		f.db.MustExec(t, a, `UPDATE documents SET pages_state = 'proposed', pages_proposal = $2::jsonb, page_count = 4 WHERE id = $1`, d.ID, string(prop))
	}
	rot := up(a, "drehen.pdf", scan(4, 2), scope.Private, SourceUpload, "")
	rot2 := up(a, "drehen2.pdf", scan(5, 2), scope.Private, SourceUpload, "")
	m1, m2 := up(a, "teil1.pdf", scan(6, 1), scope.Private, SourceUpload, ""), up(a, "teil2.pdf", scan(7, 1), scope.Private, SourceUpload, "")
	m3, m4 := up(a, "teil3.pdf", scan(8, 1), scope.Private, SourceUpload, ""), up(a, "teil4.pdf", scan(9, 1), scope.Private, SourceUpload, "")
	gone1, gone2 := up(a, "weg1.pdf", uniquePDF(), scope.Private, SourceUpload, ""), up(a, "weg2.pdf", uniquePDF(), scope.Private, SourceUpload, "")
	if _, _, err := f.svc.AddPDFPassword(ctx, a, NewPDFPassword{Label: "Bank", SenderMatch: "muster-bank", Password: "geheim-1"}); err != nil {
		t.Fatal(err)
	}
	// Boris's papers.
	doctor := up(b, "arztbrief.pdf", uniquePDF(), scope.Private, SourceUpload, "")
	extract(b, doctor.ID, "other", contractExtraction("other", "Praxis Muster", "2026-08-01", "0.00", "none"))
	car := up(b, "kfz.pdf", uniquePDF(), scope.Household, SourceUpload, "")
	extract(b, car.ID, "insurance", contractExtraction("insurance", "Muster Versicherung", "2026-02-01", "480.00", "none"))
	bMail := up(b, "boris_mail.pdf", uniquePDF(), scope.Private, SourceGmail, "msg-b1")
	extract(b, bMail.ID, "invoice", contractExtraction("invoice", "Muster Shop", "2026-11-11", "19.99", "none"))

	pairs, err := f.svc.DuplexPairs(ctx, a, PairProposed)
	if err != nil || len(pairs) != 1 {
		t.Fatalf("pairs %d %v", len(pairs), err)
	}
	pair := pairs[0]

	who := a
	h := rpctest.Mount(t, &who, func(mux *http.ServeMux, chain httpx.Chain) { Mount(mux, chain, NewServer(f.svc, 20<<20), discard) },
		func(s *rpc.Servers) { NewRPCServer(f.svc).Register(s.Public) })
	ign := []string{"content_url", "source_key", "source_keys"}
	list := rpctest.Shape{Rest: paged, Ignore: ign}
	plainShape := rpctest.Shape{Ignore: ign}
	// REST writes the oldest version's link source as ""; the RPC leaves it unset.
	versionsShape := rpctest.Shape{Rest: func(v any) any {
		for _, k := range []string{"chain", "candidates"} {
			l, _ := v.(map[string]any)[k].([]any)
			for _, x := range l {
				if m := x.(map[string]any); m["source"] == "" {
					delete(m, "source")
				}
			}
		}
		return v
	}, Ignore: vocabKeys}
	document := rpctest.Shape{Wrap: "document", Ignore: ign}
	changed := rpctest.Shape{Wrap: "document", Ignore: append([]string{"content_url", "updated_at"}, vocabKeys...)}

	listOp := func(query string, req *documentsv1.ListDocumentsRequest) rpctest.Op {
		return op("GET", "/api/documents"+query, "", documentsv1connect.DocumentServiceListDocumentsProcedure, req,
			&documentsv1.ListDocumentsResponse{})
	}
	byID := func(path, procedure string, req, resp proto.Message) func(uuid.UUID) rpctest.Op {
		return func(id uuid.UUID) rpctest.Op {
			r, p := proto.Clone(req), proto.Clone(resp)
			r.ProtoReflect().Set(r.ProtoReflect().Descriptor().Fields().ByName("id"), protoreflect.ValueOfString(id.String()))
			return op("GET", "/api/documents/"+id.String()+path, "", procedure, r, p)
		}
	}
	getDoc := byID("", documentsv1connect.DocumentServiceGetDocumentProcedure, &documentsv1.GetDocumentRequest{}, &documentsv1.GetDocumentResponse{})
	related := byID("/related", documentsv1connect.DocumentServiceListRelatedDocumentRecordsProcedure,
		&documentsv1.ListRelatedDocumentRecordsRequest{}, &documentsv1.ListRelatedDocumentRecordsResponse{})
	versions := byID("/versions", documentsv1connect.DocumentServiceGetDocumentVersionsProcedure, &documentsv1.GetDocumentVersionsRequest{},
		&documentsv1.GetDocumentVersionsResponse{})
	lineage := byID("/lineage", documentsv1connect.DocumentServiceGetDocumentLineageProcedure, &documentsv1.GetDocumentLineageRequest{},
		&documentsv1.GetDocumentLineageResponse{})
	facets := func(query string, ls commonv1.ListScope) rpctest.Op {
		return op("GET", "/api/documents/facets"+query, "", documentsv1connect.DocumentServiceGetDocumentFacetsProcedure,
			&documentsv1.GetDocumentFacetsRequest{Scope: ls}, &documentsv1.GetDocumentFacetsResponse{})
	}
	duplexList := func(query string, st documentsv1.DuplexState) rpctest.Op {
		return op("GET", "/api/documents/duplex"+query, "", documentsv1connect.DocumentServiceListDuplexPairsProcedure,
			&documentsv1.ListDuplexPairsRequest{State: st}, &documentsv1.ListDuplexPairsResponse{})
	}
	passwords := op("GET", "/api/documents/pdf-passwords", "", documentsv1connect.DocumentServiceListPdfPasswordsProcedure,
		&documentsv1.ListPdfPasswordsRequest{}, &documentsv1.ListPdfPasswordsResponse{})
	profile := op("GET", "/api/documents/scan-profile", "", documentsv1connect.DocumentServiceGetScanProfileProcedure,
		&documentsv1.GetScanProfileRequest{}, &documentsv1.GetScanProfileResponse{})

	annas := []Document{inv, invCopy, lease, lease2, letter, mailInv, plain, fronts, backs, stack, stack2, stack3, rot, rot2, m1, m2, m3, m4, gone1, gone2}
	boris := []Document{doctor, car, bMail}
	shared := map[uuid.UUID]bool{lease.ID: true, lease2.ID: true, mailInv.ID: true, car.ID: true}
	str := func(s string) *string { return &s }
	queries := []struct {
		query string
		req   *documentsv1.ListDocumentsRequest
	}{
		{"", &documentsv1.ListDocumentsRequest{}},
		{"?scope=mine", &documentsv1.ListDocumentsRequest{Scope: commonv1.ListScope_LIST_SCOPE_MINE}},
		{"?scope=household", &documentsv1.ListDocumentsRequest{Scope: commonv1.ListScope_LIST_SCOPE_HOUSEHOLD}},
		{"?scope=all&sort=amount_desc", &documentsv1.ListDocumentsRequest{Scope: commonv1.ListScope_LIST_SCOPE_ALL, Sort: documentsv1.Sort_SORT_AMOUNT_DESC}},
		{"?q=Muster", &documentsv1.ListDocumentsRequest{Q: "Muster"}},
		{"?q=Kontor", &documentsv1.ListDocumentsRequest{Q: "Kontor"}},
		{"?type=invoice", &documentsv1.ListDocumentsRequest{Type: documentsv1.DocTypeFilter_DOC_TYPE_FILTER_INVOICE}},
		{"?type=unknown&sort=added", &documentsv1.ListDocumentsRequest{Type: documentsv1.DocTypeFilter_DOC_TYPE_FILTER_UNKNOWN, Sort: documentsv1.Sort_SORT_ADDED}},
		{"?source=gmail", &documentsv1.ListDocumentsRequest{Source: documentsv1.Source_SOURCE_GMAIL}},
		{"?status=extracted&visibility=household", &documentsv1.ListDocumentsRequest{Status: documentsv1.DocumentStatus_DOCUMENT_STATUS_EXTRACTED,
			Visibility: commonv1.Visibility_VISIBILITY_HOUSEHOLD}},
		{"?from=2025-06-01&to=2026-10-31", &documentsv1.ListDocumentsRequest{From: "2025-06-01", To: "2026-10-31"}},
		{"?amount_min=100&amount_max=500.5&sort=amount_asc", &documentsv1.ListDocumentsRequest{AmountMin: str("100"), AmountMax: str("500.5"),
			Sort: documentsv1.Sort_SORT_AMOUNT_ASC}},
		{"?merchant=" + url.QueryEscape("Muster Hausverwaltung") + "&current_only=true", &documentsv1.ListDocumentsRequest{Merchant: "Muster Hausverwaltung",
			CurrentOnly: true}},
		{"?tax=relevant", &documentsv1.ListDocumentsRequest{Tax: "relevant"}},
	}

	for _, as := range []struct {
		name      string
		sc        scope.Scope
		own, peer []Document
	}{{"Anna", a, annas, boris}, {"Boris", b, boris, annas}} {
		who = as.sc
		n := func(s string) string { return s + " as " + as.name }
		for _, q := range queries {
			rpctest.Same(t, h, n("ListDocuments"+q.query), listOp(q.query, q.req), list)
		}
		// Page by page: REST's cursor is the RPC's token.
		var next string
		pages := 0
		for {
			target, req := "/api/documents?limit=3", &documentsv1.ListDocumentsRequest{PageSize: 3, PageToken: next}
			if next != "" {
				target += "&cursor=" + url.QueryEscape(next)
			}
			got := rpctest.Same(t, h, n(fmt.Sprintf("ListDocuments page %d", pages+1)), listOp(target[len("/api/documents"):], req), list)
			pages++
			next, _ = got.(map[string]any)["next_cursor"].(string)
			if next == "" || pages > 20 {
				break
			}
		}
		if pages < 2 {
			t.Errorf("%s: %d pages of 3", as.name, pages)
		}
		for _, fq := range []struct {
			query string
			ls    commonv1.ListScope
		}{{"", 0}, {"?scope=mine", commonv1.ListScope_LIST_SCOPE_MINE}, {"?scope=household", commonv1.ListScope_LIST_SCOPE_HOUSEHOLD}} {
			rpctest.Same(t, h, n("GetDocumentFacets"+fq.query), facets(fq.query, fq.ls), plainShape)
		}
		for _, d := range append(append([]Document{}, as.own...), as.peer...) {
			mine := d.OwnerID == as.sc.UserID
			if !mine && !shared[d.ID] {
				for _, o := range []func(uuid.UUID) rpctest.Op{getDoc, related, versions, lineage} {
					rpctest.Fails(t, h, n("the other's private "+d.Filename), "not_found", o(d.ID))
				}
				continue
			}
			rpctest.Same(t, h, n("GetDocument "+d.Filename), getDoc(d.ID), document)
			rpctest.Same(t, h, n("ListRelatedDocumentRecords "+d.Filename), related(d.ID), plainShape)
			rpctest.Same(t, h, n("GetDocumentVersions "+d.Filename), versions(d.ID), versionsShape)
			rpctest.Same(t, h, n("GetDocumentLineage "+d.Filename), lineage(d.ID), plainShape)
		}
		rpctest.Same(t, h, n("ListPdfPasswords"), passwords, plainShape)
		for _, d := range []struct {
			query string
			st    documentsv1.DuplexState
		}{{"", 0}, {"?state=proposed", documentsv1.DuplexState_DUPLEX_STATE_PROPOSED}, {"?state=merged", documentsv1.DuplexState_DUPLEX_STATE_MERGED}} {
			rpctest.Same(t, h, n("ListDuplexPairs"+d.query), duplexList(d.query, d.st), plainShape)
		}
		rpctest.Same(t, h, n("GetScanProfile"), profile, rpctest.Shape{Wrap: "profile", Ignore: vocabKeys})
	}

	// What Anna sees that is not plain: copies folded, the GiroCode, her source emails, her pair,
	// her password; and the versions of the lease.
	who = a
	if got := rpctest.Same(t, h, "GetDocument invoice", getDoc(inv.ID), document).(map[string]any); got["epc"] == nil || got["total"] != "119.00" || got["date_source"] != "document" {
		t.Errorf("Anna's invoice: %v", got)
	}
	if got := rpctest.Same(t, h, "GetDocument fronts", getDoc(fronts.ID), document).(map[string]any); got["duplex"] == nil {
		t.Errorf("Anna's fronts: no pair: %v", got["duplex"])
	}
	if got := rpctest.Same(t, h, "GetDocument stack", getDoc(stack.ID), document).(map[string]any); got["pages_proposal"] == nil {
		t.Error("Anna's stack: no proposal")
	}
	if got := rpctest.Same(t, h, "related letter", related(letter.ID), plainShape).(map[string]any); len(got["items"].([]any)) != 1 {
		t.Errorf("Anna's letter: related %v", got)
	}
	if got := rpctest.Same(t, h, "versions lease", versions(lease2.ID), versionsShape).(map[string]any); len(got["chain"].([]any)) != 2 {
		t.Errorf("lease versions: %v", got)
	}

	// Boris: Anna's private papers, mail-derived ones included, are nowhere in his answers, and her
	// shared ones carry no source email, proposal, pair or unlocked flag.
	who = b
	secrets := []string{"Kontor Nord", "Auskunftei", "rechnung.pdf", "auskunft.pdf", "stapel", "Bank"}
	for _, d := range annas {
		if !shared[d.ID] {
			secrets = append(secrets, d.ID.String())
		}
	}
	reads := []rpctest.Op{facets("", 0), passwords, duplexList("", 0), profile, related(mailInv.ID), getDoc(mailInv.ID), related(lease2.ID)}
	for _, q := range queries {
		reads = append(reads, listOp(q.query, q.req))
	}
	for _, o := range reads {
		code, body := rpctest.Do(t, h, o.Method, o.Target, "")
		if rc, reason := rpctest.Call(t, h, o.Procedure, o.Req, o.Resp); code != http.StatusOK || rc != http.StatusOK {
			t.Fatalf("%s: REST %d, RPC %d %q", o.Target, code, rc, reason)
		}
		rpcBody := asJSON(t, o.Resp)
		for _, s := range secrets {
			if strings.Contains(string(body), s) || strings.Contains(rpcBody, s) {
				t.Errorf("%s: the spouse sees Anna's %q", o.Target, s)
			}
		}
		if strings.Contains(rpcBody, "/inbox?open=email:") || strings.Contains(string(body), "/inbox?open=email:") {
			t.Errorf("%s: the spouse sees Anna's source email", o.Target)
		}
	}
	if got := rpctest.Same(t, h, "Boris's list total", listOp("", &documentsv1.ListDocumentsRequest{}), list).(map[string]any); got["total"] != float64(6) {
		t.Errorf("Boris counts %v documents, want 6 (his three and Anna's three shared)", got["total"])
	}

	// The spouse changes none of Anna's papers: shared ones answer not_owner, private ones
	// not_found, through both APIs alike.
	refuse := func(name string, o rpctest.Op) {
		t.Helper()
		code, body := rpctest.Do(t, h, o.Method, o.Target, o.Body)
		if code/100 == 2 {
			t.Errorf("%s: REST %d %s", name, code, body)
			return
		}
		rpctest.Fails(t, h, name, rpctest.Problem(t, body), o)
		if c := rpctest.Problem(t, body); c != "not_found" && c != "not_owner" {
			t.Errorf("%s: refused with %s", name, c)
		}
	}
	idBody := func(id uuid.UUID, path, body, procedure string, req, resp proto.Message) rpctest.Op {
		return op("POST", "/api/documents/"+id.String()+path, body, procedure, req, resp)
	}
	for _, d := range []Document{lease2, mailInv, inv, letter, stack} {
		id := d.ID.String()
		refuse("UpdateDocument "+d.Filename, op("PATCH", "/api/documents/"+id, `{"title":"Boris"}`, documentsv1connect.DocumentServiceUpdateDocumentProcedure,
			&documentsv1.UpdateDocumentRequest{Id: id, Title: str("Boris")}, &documentsv1.UpdateDocumentResponse{}))
		refuse("DeleteDocument "+d.Filename, op("DELETE", "/api/documents/"+id, "", documentsv1connect.DocumentServiceDeleteDocumentProcedure,
			&documentsv1.DeleteDocumentRequest{Id: id}, &documentsv1.DeleteDocumentResponse{}))
		refuse("SetDocumentSupersedes "+d.Filename, op("PUT", "/api/documents/"+id+"/supersedes", `{}`,
			documentsv1connect.DocumentServiceSetDocumentSupersedesProcedure, &documentsv1.SetDocumentSupersedesRequest{Id: id},
			&documentsv1.SetDocumentSupersedesResponse{}))
		refuse("DetectDocumentPages "+d.Filename, idBody(d.ID, "/pages/detect", "", documentsv1connect.DocumentServiceDetectDocumentPagesProcedure,
			&documentsv1.DetectDocumentPagesRequest{Id: id}, &documentsv1.DetectDocumentPagesResponse{}))
		refuse("DismissDocumentPages "+d.Filename, idBody(d.ID, "/pages/dismiss", "", documentsv1connect.DocumentServiceDismissDocumentPagesProcedure,
			&documentsv1.DismissDocumentPagesRequest{Id: id}, &documentsv1.DismissDocumentPagesResponse{}))
		refuse("RotateDocumentPages "+d.Filename, idBody(d.ID, "/pages/rotate", `{"pages":[1],"degrees":90}`,
			documentsv1connect.DocumentServiceRotateDocumentPagesProcedure, &documentsv1.RotateDocumentPagesRequest{Id: id, Pages: []int32{1}, Degrees: 90},
			&documentsv1.RotateDocumentPagesResponse{}))
		refuse("DeleteDocumentPages "+d.Filename, idBody(d.ID, "/pages/delete", `{"pages":[1]}`,
			documentsv1connect.DocumentServiceDeleteDocumentPagesProcedure, &documentsv1.DeleteDocumentPagesRequest{Id: id, Pages: []int32{1}},
			&documentsv1.DeleteDocumentPagesResponse{}))
		refuse("ReactivateDocument "+d.Filename, idBody(d.ID, "/reactivate", "", documentsv1connect.DocumentServiceReactivateDocumentProcedure,
			&documentsv1.ReactivateDocumentRequest{Id: id}, &documentsv1.ReactivateDocumentResponse{}))
		refuse("RestoreDocumentOriginal "+d.Filename, idBody(d.ID, "/restore-original", "", documentsv1connect.DocumentServiceRestoreDocumentOriginalProcedure,
			&documentsv1.RestoreDocumentOriginalRequest{Id: id}, &documentsv1.RestoreDocumentOriginalResponse{}))
		refuse("MergeDocuments "+d.Filename, idBody(d.ID, "/merge", fmt.Sprintf(`{"other_id":%q}`, car.ID),
			documentsv1connect.DocumentServiceMergeDocumentsProcedure, &documentsv1.MergeDocumentsRequest{Id: id, OtherId: car.ID.String()},
			&documentsv1.MergeDocumentsResponse{}))
		refuse("DetectDocumentDuplex "+d.Filename, idBody(d.ID, "/duplex/detect", "", documentsv1connect.DocumentServiceDetectDocumentDuplexProcedure,
			&documentsv1.DetectDocumentDuplexRequest{Id: id}, &documentsv1.DetectDocumentDuplexResponse{}))
	}
	pid := pair.ID.String()
	refuse("AcceptDuplexPair", op("POST", "/api/documents/duplex/accept/"+pid, `{"order":"reversed"}`, documentsv1connect.DocumentServiceAcceptDuplexPairProcedure,
		&documentsv1.AcceptDuplexPairRequest{Id: pid, Order: documentsv1.DuplexOrder_DUPLEX_ORDER_REVERSED}, &documentsv1.AcceptDuplexPairResponse{}))
	refuse("DismissDuplexPair", op("POST", "/api/documents/duplex/dismiss/"+pid, "", documentsv1connect.DocumentServiceDismissDuplexPairProcedure,
		&documentsv1.DismissDuplexPairRequest{Id: pid}, &documentsv1.DismissDuplexPairResponse{}))
	refuse("UndoDuplexPair", op("POST", "/api/documents/duplex/undo/"+pid, "", documentsv1connect.DocumentServiceUndoDuplexPairProcedure,
		&documentsv1.UndoDuplexPairRequest{Id: pid}, &documentsv1.UndoDuplexPairResponse{}))
	refuse("CreateDuplexPair", op("POST", "/api/documents/duplex", fmt.Sprintf(`{"fronts_id":%q,"backs_id":%q}`, fronts.ID, backs.ID),
		documentsv1connect.DocumentServiceCreateDuplexPairProcedure, &documentsv1.CreateDuplexPairRequest{FrontsId: fronts.ID.String(),
			BacksId: backs.ID.String()}, &documentsv1.CreateDuplexPairResponse{}))
	annaPw, err := f.svc.PDFPasswords(ctx, a)
	if err != nil || len(annaPw) != 1 {
		t.Fatalf("Anna's passwords: %v %v", annaPw, err)
	}
	refuse("DeletePdfPassword", op("DELETE", "/api/documents/pdf-passwords/"+annaPw[0].ID.String(), "",
		documentsv1connect.DocumentServiceDeletePdfPasswordProcedure, &documentsv1.DeletePdfPasswordRequest{Id: annaPw[0].ID.String()},
		&documentsv1.DeletePdfPasswordResponse{}))

	// Anna's changes, each through both APIs.
	who = a
	// matchesGet: an RPC's document is what REST's GET shows of it afterwards (less the GET-only
	// fields, and those a part reads in later).
	matchesGet := func(name string, d *documentsv1.Document, later ...string) {
		t.Helper()
		code, body := rpctest.Do(t, h, "GET", "/api/documents/"+d.GetId(), "")
		if code != http.StatusOK {
			t.Fatalf("%s: GET %d %s", name, code, body)
		}
		drop := append([]string{"content_url", "duplicates", "extracted", "duplex", "snippet", "source_key"}, later...)
		rpctest.Equal(t, name, rpctest.Normalize(rpctest.REST(t, body), drop), rpctest.Normalize(rpctest.RESTShape(t, d), drop))
	}
	call := func(name, procedure string, req, resp proto.Message) {
		t.Helper()
		if code, reason := rpctest.Call(t, h, procedure, req, resp); code != http.StatusOK {
			t.Fatalf("%s: RPC %d %q", name, code, reason)
		}
	}
	rest := func(name, method, target, body string, want int) map[string]any {
		t.Helper()
		code, out := rpctest.Do(t, h, method, target, body)
		if code != want {
			t.Fatalf("%s: REST %d %s", name, code, out)
		}
		if len(out) == 0 {
			return nil
		}
		m, _ := rpctest.REST(t, out).(map[string]any)
		return m
	}
	for _, c := range []struct {
		body string
		req  *documentsv1.UpdateDocumentRequest
	}{
		{`{"title":"Rechnung Oktober"}`, &documentsv1.UpdateDocumentRequest{Title: str("Rechnung Oktober")}},
		{`{"visibility":"household","original_location":"Ordner Steuer"}`, &documentsv1.UpdateDocumentRequest{
			Visibility: commonv1.Visibility_VISIBILITY_HOUSEHOLD.Enum(), OriginalLocation: str("Ordner Steuer")}},
		{`{"visibility":"private","original_location":""}`, &documentsv1.UpdateDocumentRequest{
			Visibility: commonv1.Visibility_VISIBILITY_PRIVATE.Enum(), OriginalLocation: str("")}},
	} {
		c.req.Id = inv.ID.String()
		rpctest.Same(t, h, "UpdateDocument "+c.body, op("PATCH", "/api/documents/"+inv.ID.String(), c.body,
			documentsv1connect.DocumentServiceUpdateDocumentProcedure, c.req, &documentsv1.UpdateDocumentResponse{}), changed)
	}
	rpctest.Fails(t, h, "UpdateDocument blank title", "bad_request", op("PATCH", "/api/documents/"+inv.ID.String(), `{"title":"   "}`,
		documentsv1connect.DocumentServiceUpdateDocumentProcedure, &documentsv1.UpdateDocumentRequest{Id: inv.ID.String(), Title: str("   ")},
		&documentsv1.UpdateDocumentResponse{}))
	for _, c := range []struct {
		body string
		req  *documentsv1.SetDocumentSupersedesRequest
	}{
		{`{}`, &documentsv1.SetDocumentSupersedesRequest{Id: lease2.ID.String()}},
		{fmt.Sprintf(`{"older_id":%q}`, lease.ID), &documentsv1.SetDocumentSupersedesRequest{Id: lease2.ID.String(), OlderId: str(lease.ID.String())}},
	} {
		rpctest.Same(t, h, "SetDocumentSupersedes "+c.body, op("PUT", "/api/documents/"+lease2.ID.String()+"/supersedes", c.body,
			documentsv1connect.DocumentServiceSetDocumentSupersedesProcedure, c.req, &documentsv1.SetDocumentSupersedesResponse{}), changed)
	}
	rpctest.Fails(t, h, "SetDocumentSupersedes Boris's", "not_found", op("PUT", "/api/documents/"+lease2.ID.String()+"/supersedes",
		fmt.Sprintf(`{"older_id":%q}`, doctor.ID), documentsv1connect.DocumentServiceSetDocumentSupersedesProcedure,
		&documentsv1.SetDocumentSupersedesRequest{Id: lease2.ID.String(), OlderId: str(doctor.ID.String())}, &documentsv1.SetDocumentSupersedesResponse{}))
	rest("DetectDocumentVersions first", "POST", "/api/documents/versions/detect", "", http.StatusOK)
	rpctest.Same(t, h, "DetectDocumentVersions", op("POST", "/api/documents/versions/detect", "", documentsv1connect.DocumentServiceDetectDocumentVersionsProcedure,
		&documentsv1.DetectDocumentVersionsRequest{}, &documentsv1.DetectDocumentVersionsResponse{}), plainShape)

	// Passwords: one added and one forgotten through each API.
	added := rest("AddPdfPassword", "POST", "/api/documents/pdf-passwords", `{"label":"Sparkasse","sender_match":"sparkasse","password":"geheim-2"}`,
		http.StatusCreated)
	var rpcAdded documentsv1.AddPdfPasswordResponse
	call("AddPdfPassword", documentsv1connect.DocumentServiceAddPdfPasswordProcedure, &documentsv1.AddPdfPasswordRequest{Label: "Volksbank",
		Password: "geheim-3"}, &rpcAdded)
	if added["retried"] != float64(rpcAdded.GetRetried()) || rpcAdded.GetPassword().GetLabel() != "Volksbank" ||
		strings.Contains(asJSON(t, &rpcAdded), "geheim") {
		t.Errorf("added: REST %v, RPC %v", added, &rpcAdded)
	}
	if got := rpctest.Same(t, h, "ListPdfPasswords three", passwords, plainShape).(map[string]any); len(got["items"].([]any)) != 3 ||
		got["configured"] != true {
		t.Errorf("passwords: %v", got)
	}
	rest("DeletePdfPassword", "DELETE", "/api/documents/pdf-passwords/"+added["password"].(map[string]any)["id"].(string), "", http.StatusNoContent)
	call("DeletePdfPassword", documentsv1connect.DocumentServiceDeletePdfPasswordProcedure,
		&documentsv1.DeletePdfPasswordRequest{Id: rpcAdded.GetPassword().GetId()}, &documentsv1.DeletePdfPasswordResponse{})
	rpctest.Same(t, h, "ListPdfPasswords one", passwords, plainShape)

	// The page work: detect, accept (split), dismiss, rotate, delete pages, restore, merge,
	// reactivate; refused on a stale file.
	rpctest.Same(t, h, "DetectDocumentPages", idBody(rot.ID, "/pages/detect", "", documentsv1connect.DocumentServiceDetectDocumentPagesProcedure,
		&documentsv1.DetectDocumentPagesRequest{Id: rot.ID.String()}, &documentsv1.DetectDocumentPagesResponse{}), changed)
	var split documentsv1.AcceptDocumentPagesResponse
	call("AcceptDocumentPages", documentsv1connect.DocumentServiceAcceptDocumentPagesProcedure, &documentsv1.AcceptDocumentPagesRequest{
		Id: stack.ID.String(), Parts: []*documentsv1.PagePart{{Pages: []int32{1, 2}, Title: str("Brief eins")}, {Pages: []int32{3, 4}}}}, &split)
	if len(split.GetDocuments()) != 2 || split.GetSource().GetStatus() != documentsv1.DocumentStatus_DOCUMENT_STATUS_SPLIT {
		t.Fatalf("split: %v", &split)
	}
	matchesGet("AcceptDocumentPages source", split.GetSource())
	for _, d := range split.GetDocuments() {
		matchesGet("AcceptDocumentPages part", d, "page_count")
		id := uuid.MustParse(d.GetId())
		rpctest.Same(t, h, "GetDocumentLineage part", lineage(id), plainShape)
	}
	rpctest.Same(t, h, "GetDocumentLineage source", lineage(stack.ID), plainShape)
	if got := rest("AcceptDocumentPages REST", "POST", "/api/documents/"+stack2.ID.String()+"/pages/accept",
		`{"parts":[{"pages":[1,2,3]}],"drop":[4]}`, http.StatusOK); got["source"].(map[string]any)["page_count"] != float64(3) {
		t.Errorf("accept in place: %v", got["source"])
	}
	rpctest.Fails(t, h, "AcceptDocumentPages bad plan", "bad_request", idBody(stack3.ID, "/pages/accept", `{"parts":[{"pages":[1,9]}]}`,
		documentsv1connect.DocumentServiceAcceptDocumentPagesProcedure, &documentsv1.AcceptDocumentPagesRequest{Id: stack3.ID.String(),
			Parts: []*documentsv1.PagePart{{Pages: []int32{1, 9}}}}, &documentsv1.AcceptDocumentPagesResponse{}))
	rpctest.Same(t, h, "DismissDocumentPages", idBody(stack3.ID, "/pages/dismiss", "", documentsv1connect.DocumentServiceDismissDocumentPagesProcedure,
		&documentsv1.DismissDocumentPagesRequest{Id: stack3.ID.String()}, &documentsv1.DismissDocumentPagesResponse{}), changed)
	var re documentsv1.ReactivateDocumentResponse
	call("ReactivateDocument", documentsv1connect.DocumentServiceReactivateDocumentProcedure, &documentsv1.ReactivateDocumentRequest{Id: stack.ID.String()}, &re)
	matchesGet("ReactivateDocument", re.GetDocument())

	sha := func(id uuid.UUID) string {
		d, err := f.svc.Get(ctx, a, id)
		if err != nil {
			t.Fatal(err)
		}
		return hex.EncodeToString(d.SHA256)
	}
	rpctest.Fails(t, h, "RotateDocumentPages stale", "stale", idBody(rot.ID, "/pages/rotate", fmt.Sprintf(`{"pages":[1],"degrees":90,"sha256":"%064x"}`, 7),
		documentsv1connect.DocumentServiceRotateDocumentPagesProcedure, &documentsv1.RotateDocumentPagesRequest{Id: rot.ID.String(), Pages: []int32{1},
			Degrees: 90, Sha256: fmt.Sprintf("%064x", 7)}, &documentsv1.RotateDocumentPagesResponse{}))
	var rotated documentsv1.RotateDocumentPagesResponse
	call("RotateDocumentPages", documentsv1connect.DocumentServiceRotateDocumentPagesProcedure, &documentsv1.RotateDocumentPagesRequest{
		Id: rot.ID.String(), Pages: []int32{2}, Degrees: 180, Sha256: sha(rot.ID)}, &rotated)
	if !rotated.GetDocument().GetHasOriginal() {
		t.Error("rotated: no original kept")
	}
	matchesGet("RotateDocumentPages", rotated.GetDocument())
	rest("RotateDocumentPages REST", "POST", "/api/documents/"+rot2.ID.String()+"/pages/rotate", `{"pages":[1],"degrees":270}`, http.StatusOK)
	var cut documentsv1.DeleteDocumentPagesResponse
	call("DeleteDocumentPages", documentsv1connect.DocumentServiceDeleteDocumentPagesProcedure, &documentsv1.DeleteDocumentPagesRequest{
		Id: rot.ID.String(), Pages: []int32{1}}, &cut)
	if cut.GetDocument().GetPageCount() != 1 {
		t.Errorf("cut: %d pages", cut.GetDocument().GetPageCount())
	}
	matchesGet("DeleteDocumentPages", cut.GetDocument())
	rest("DeleteDocumentPages REST", "POST", "/api/documents/"+rot2.ID.String()+"/pages/delete", `{"pages":[2]}`, http.StatusOK)
	var restored documentsv1.RestoreDocumentOriginalResponse
	call("RestoreDocumentOriginal", documentsv1connect.DocumentServiceRestoreDocumentOriginalProcedure,
		&documentsv1.RestoreDocumentOriginalRequest{Id: rot.ID.String()}, &restored)
	if restored.GetDocument().GetHasOriginal() {
		t.Error("restored: still has an original")
	}
	matchesGet("RestoreDocumentOriginal", restored.GetDocument())
	rest("RestoreDocumentOriginal REST", "POST", "/api/documents/"+rot2.ID.String()+"/restore-original", "", http.StatusOK)
	var merged documentsv1.MergeDocumentsResponse
	call("MergeDocuments", documentsv1connect.DocumentServiceMergeDocumentsProcedure, &documentsv1.MergeDocumentsRequest{Id: m1.ID.String(),
		OtherId: m2.ID.String()}, &merged)
	matchesGet("MergeDocuments", merged.GetDocument())
	rest("MergeDocuments REST", "POST", "/api/documents/"+m3.ID.String()+"/merge", fmt.Sprintf(`{"other_id":%q}`, m4.ID), http.StatusCreated)
	rpctest.Same(t, h, "GetDocumentLineage merged", lineage(uuid.MustParse(merged.GetDocument().GetId())), plainShape)
	refuse("MergeDocuments with Boris's", idBody(rot2.ID, "/merge", fmt.Sprintf(`{"other_id":%q}`, car.ID), documentsv1connect.DocumentServiceMergeDocumentsProcedure,
		&documentsv1.MergeDocumentsRequest{Id: rot2.ID.String(), OtherId: car.ID.String()}, &documentsv1.MergeDocumentsResponse{}))
	rpctest.Fails(t, h, "MergeDocuments retired", "retired", idBody(m1.ID, "/merge", fmt.Sprintf(`{"other_id":%q}`, plain.ID),
		documentsv1connect.DocumentServiceMergeDocumentsProcedure, &documentsv1.MergeDocumentsRequest{Id: m1.ID.String(), OtherId: plain.ID.String()},
		&documentsv1.MergeDocumentsResponse{}))

	// The duplex pair: detect, merge (unset lists keep the proposal), merge again, undo, pair by
	// hand, dismiss; the profile saved through both.
	rpctest.Same(t, h, "DetectDocumentDuplex", idBody(backs.ID, "/duplex/detect", "", documentsv1connect.DocumentServiceDetectDocumentDuplexProcedure,
		&documentsv1.DetectDocumentDuplexRequest{Id: backs.ID.String()}, &documentsv1.DetectDocumentDuplexResponse{}), plainShape)
	var acc documentsv1.AcceptDuplexPairResponse
	call("AcceptDuplexPair", documentsv1connect.DocumentServiceAcceptDuplexPairProcedure, &documentsv1.AcceptDuplexPairRequest{Id: pid,
		Order: documentsv1.DuplexOrder_DUPLEX_ORDER_REVERSED, FrontsSha256: hex.EncodeToString(fronts.SHA256)}, &acc)
	if !acc.GetCreated() || acc.GetDocument().GetPageCount() != 5 {
		t.Fatalf("accept: %v", &acc)
	}
	matchesGet("AcceptDuplexPair", acc.GetDocument())
	rpctest.Same(t, h, "AcceptDuplexPair again", op("POST", "/api/documents/duplex/accept/"+pid, `{"order":"reversed"}`,
		documentsv1connect.DocumentServiceAcceptDuplexPairProcedure, &documentsv1.AcceptDuplexPairRequest{Id: pid,
			Order: documentsv1.DuplexOrder_DUPLEX_ORDER_REVERSED}, &documentsv1.AcceptDuplexPairResponse{}),
		rpctest.Shape{Rest: func(v any) any { return map[string]any{"document": v, "created": false} }, Ignore: ign})
	rpctest.Same(t, h, "ListDuplexPairs merged", duplexList("?state=merged", documentsv1.DuplexState_DUPLEX_STATE_MERGED), plainShape)
	rpctest.Same(t, h, "GetDocument merged scan", getDoc(uuid.MustParse(acc.GetDocument().GetId())), document)
	var undone documentsv1.UndoDuplexPairResponse
	call("UndoDuplexPair", documentsv1connect.DocumentServiceUndoDuplexPairProcedure, &documentsv1.UndoDuplexPairRequest{Id: pid}, &undone)
	if len(undone.GetItems()) != 2 {
		t.Fatalf("undo: %v", &undone)
	}
	for _, d := range undone.GetItems() {
		matchesGet("UndoDuplexPair", d)
	}
	made := rest("CreateDuplexPair REST", "POST", "/api/documents/duplex", fmt.Sprintf(`{"fronts_id":%q,"backs_id":%q}`, fronts.ID, backs.ID),
		http.StatusCreated)
	var dismissed documentsv1.DismissDuplexPairResponse
	call("DismissDuplexPair", documentsv1connect.DocumentServiceDismissDuplexPairProcedure, &documentsv1.DismissDuplexPairRequest{Id: made["id"].(string)},
		&dismissed)
	got := rest("ListDuplexPairs dismissed", "GET", "/api/documents/duplex?state=dismissed", "", http.StatusOK)["items"].([]any)
	if len(got) != 1 {
		t.Fatalf("dismissed: %v", got)
	}
	rpctest.Equal(t, "DismissDuplexPair", rpctest.Normalize(got[0], nil), rpctest.Normalize(rpctest.RESTShape(t, dismissed.GetPair()), nil))
	var again documentsv1.CreateDuplexPairResponse
	call("CreateDuplexPair", documentsv1connect.DocumentServiceCreateDuplexPairProcedure, &documentsv1.CreateDuplexPairRequest{
		FrontsId: fronts.ID.String(), BacksId: backs.ID.String()}, &again)
	rpctest.Same(t, h, "ListDuplexPairs proposed", duplexList("?state=proposed", documentsv1.DuplexState_DUPLEX_STATE_PROPOSED), plainShape)
	rest("AcceptDuplexPair REST", "POST", "/api/documents/duplex/accept/"+again.GetPair().GetId(), `{"order":"same","drop_backs":[]}`, http.StatusCreated)
	rpctest.Fails(t, h, "DismissDuplexPair merged", "pair_state", op("POST", "/api/documents/duplex/dismiss/"+again.GetPair().GetId(), "",
		documentsv1connect.DocumentServiceDismissDuplexPairProcedure, &documentsv1.DismissDuplexPairRequest{Id: again.GetPair().GetId()},
		&documentsv1.DismissDuplexPairResponse{}))
	rpctest.Same(t, h, "ListDuplexPairs merged again", duplexList("?state=merged", documentsv1.DuplexState_DUPLEX_STATE_MERGED), plainShape)
	prof := `{"enabled":true,"sources":["drive","upload"],"filename_pattern":"^scan_(\\d{14})\\.pdf$","ts_layout":"20060102150405",` +
		`"window_s":300,"created_window_s":900,"order_prior":"same","auto_merge":false}`
	rpctest.Same(t, h, "PutScanProfile", op("PUT", "/api/documents/scan-profile", prof, documentsv1connect.DocumentServicePutScanProfileProcedure,
		&documentsv1.PutScanProfileRequest{Enabled: true, Sources: []documentsv1.Source{documentsv1.Source_SOURCE_DRIVE, documentsv1.Source_SOURCE_UPLOAD},
			FilenamePattern: `^scan_(\d{14})\.pdf$`, TsLayout: "20060102150405", WindowS: 300, CreatedWindowS: 900,
			OrderPrior: documentsv1.DuplexOrder_DUPLEX_ORDER_SAME}, &documentsv1.PutScanProfileResponse{}), rpctest.Shape{Wrap: "profile", Ignore: vocabKeys})
	rpctest.Fails(t, h, "PutScanProfile bad pattern", "bad_request", op("PUT", "/api/documents/scan-profile",
		strings.Replace(prof, `"^scan_(\\d{14})\\.pdf$"`, `"(["`, 1), documentsv1connect.DocumentServicePutScanProfileProcedure,
		&documentsv1.PutScanProfileRequest{Enabled: true, Sources: []documentsv1.Source{documentsv1.Source_SOURCE_DRIVE}, FilenamePattern: "([",
			TsLayout: "20060102150405", WindowS: 300, CreatedWindowS: 900, OrderPrior: documentsv1.DuplexOrder_DUPLEX_ORDER_SAME},
		&documentsv1.PutScanProfileResponse{}))
	who = b
	rpctest.Same(t, h, "GetScanProfile Boris after", profile, rpctest.Shape{Wrap: "profile", Ignore: vocabKeys})

	// «Повторить» of «Входящие → Не распознано» (RPC only, no REST twin): a failed reading goes
	// back to uploaded with a new extraction job; anything else is refused, and the spouse finds
	// none of Anna's documents to retry.
	who = a
	f.db.MustExec(t, a, `UPDATE documents SET status = 'failed' WHERE id = $1`, gone1.ID)
	retry := func(id uuid.UUID) (int, string) {
		return rpctest.Call(t, h, documentsv1connect.DocumentServiceRetryDocumentExtractionProcedure,
			&documentsv1.RetryDocumentExtractionRequest{Id: id.String()}, &documentsv1.RetryDocumentExtractionResponse{})
	}
	who = b
	if code, reason := retry(gone1.ID); code == http.StatusOK || reason != "not_found" {
		t.Errorf("Boris retries Anna's private document: %d %q", code, reason)
	}
	if code, reason := retry(lease2.ID); code == http.StatusOK || (reason != "not_found" && reason != "not_owner") {
		t.Errorf("Boris retries Anna's shared document: %d %q", code, reason)
	}
	who = a
	var retried documentsv1.RetryDocumentExtractionResponse
	call("RetryDocumentExtraction", documentsv1connect.DocumentServiceRetryDocumentExtractionProcedure,
		&documentsv1.RetryDocumentExtractionRequest{Id: gone1.ID.String()}, &retried)
	if st := retried.GetDocument().GetStatus(); st != documentsv1.DocumentStatus_DOCUMENT_STATUS_UPLOADED {
		t.Errorf("retried document status %v, want uploaded", st)
	}
	matchesGet("RetryDocumentExtraction", retried.GetDocument())
	if code, reason := retry(gone1.ID); code == http.StatusOK || reason != "bad_request" {
		t.Errorf("a retry of a document that did not fail: %d %q", code, reason)
	}

	// Deleting: one through each API; both are gone for both APIs.
	who = a
	rest("DeleteDocument REST", "DELETE", "/api/documents/"+gone1.ID.String(), "", http.StatusNoContent)
	call("DeleteDocument", documentsv1connect.DocumentServiceDeleteDocumentProcedure, &documentsv1.DeleteDocumentRequest{Id: gone2.ID.String()},
		&documentsv1.DeleteDocumentResponse{})
	for _, d := range []Document{gone1, gone2} {
		rpctest.Fails(t, h, "GetDocument deleted", "not_found", getDoc(d.ID))
	}

	// The RPC names the file by its plain HTTP path, which serves it.
	var one documentsv1.GetDocumentResponse
	call("GetDocument content_url", documentsv1connect.DocumentServiceGetDocumentProcedure, &documentsv1.GetDocumentRequest{Id: inv.ID.String()}, &one)
	if code, body := rpctest.Do(t, h, "GET", one.GetDocument().GetContentUrl(), ""); code != http.StatusOK || !strings.HasPrefix(string(body), "%PDF") {
		t.Errorf("content_url %s: %d", one.GetDocument().GetContentUrl(), code)
	}
	if code, _ := rpctest.Call(t, h, documentsv1connect.DocumentServiceGetDocumentProcedure, &documentsv1.GetDocumentRequest{Id: "x"},
		&documentsv1.GetDocumentResponse{}); code != http.StatusBadRequest {
		t.Errorf("a bad id: RPC %d", code)
	}
}

func asJSON(t *testing.T, m proto.Message) string {
	t.Helper()
	b, err := rpc.Codec().MarshalOptions.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
