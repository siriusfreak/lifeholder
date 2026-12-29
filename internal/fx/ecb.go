package fx

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/csv"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/shopspring/decimal"

	fxport "github.com/siriusfreak/lifeholder/internal/fx/port"
)

// DefaultECBURL is the base of the ECB's euro reference rate files.
const DefaultECBURL = "https://www.ecb.europa.eu/stats/eurofxref"

const (
	histFile = "/eurofxref-hist.zip"     // every fixing since 1999, CSV inside a zip
	recent   = "/eurofxref-hist-90d.xml" // the last 90 days
	// maxDownload bounds a response (the full history is about 600 KB zipped, 2 MB unzipped).
	maxDownload = 16 << 20
)

// Fetcher reads quotes from the ECB.
type Fetcher interface {
	// Fetch returns quotes per currency: the whole history when full, else the last 90 days.
	Fetch(ctx context.Context, full bool) (map[string][]fxport.Quote, error)
}

// ECB is the Fetcher over the ECB's public files.
type ECB struct {
	Base   string
	Client *http.Client
}

// Fetch implements Fetcher.
func (e ECB) Fetch(ctx context.Context, full bool) (map[string][]fxport.Quote, error) {
	base := strings.TrimRight(cmpOr(e.Base, DefaultECBURL), "/")
	path := recent
	if full {
		path = histFile
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+path, nil)
	if err != nil {
		return nil, err
	}
	client := e.Client
	if client == nil {
		client = &http.Client{Timeout: time.Minute}
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("ecb: status %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxDownload+1))
	if err != nil {
		return nil, err
	}
	if len(body) > maxDownload {
		return nil, errors.New("ecb: response too large")
	}
	if full {
		return parseHistZip(body)
	}
	return parseXML(bytes.NewReader(body))
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// parseHistZip reads eurofxref-hist.csv from the zip.
func parseHistZip(b []byte) (map[string][]fxport.Quote, error) {
	zr, err := zip.NewReader(bytes.NewReader(b), int64(len(b)))
	if err != nil {
		return nil, fmt.Errorf("ecb: zip: %w", err)
	}
	for _, f := range zr.File {
		if !strings.HasSuffix(strings.ToLower(f.Name), ".csv") {
			continue
		}
		if f.UncompressedSize64 > maxDownload*4 {
			return nil, errors.New("ecb: csv too large")
		}
		rc, err := f.Open()
		if err != nil {
			return nil, err
		}
		defer rc.Close()
		return parseHistCSV(io.LimitReader(rc, maxDownload*4))
	}
	return nil, errors.New("ecb: no csv in the zip")
}

// parseHistCSV reads «Date,USD,JPY,…» rows; «N/A» and empty cells are no fixing.
func parseHistCSV(r io.Reader) (map[string][]fxport.Quote, error) {
	cr := csv.NewReader(r)
	cr.FieldsPerRecord = -1
	cr.TrimLeadingSpace = true
	head, err := cr.Read()
	if err != nil {
		return nil, fmt.Errorf("ecb: header: %w", err)
	}
	if len(head) == 0 || !strings.EqualFold(strings.TrimSpace(strings.TrimPrefix(head[0], "\ufeff")), "Date") {
		return nil, errors.New("ecb: unexpected header")
	}
	out := map[string][]fxport.Quote{}
	for {
		rec, err := cr.Read()
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil {
			return nil, fmt.Errorf("ecb: %w", err)
		}
		day, err := time.Parse(time.DateOnly, strings.TrimSpace(rec[0]))
		if err != nil || day.Before(historyFloor) {
			continue
		}
		for i := 1; i < len(rec) && i < len(head); i++ {
			addQuote(out, head[i], day, rec[i])
		}
	}
}

type xmlEnvelope struct {
	Cube struct {
		Days []struct {
			Time  string `xml:"time,attr"`
			Rates []struct {
				Currency string `xml:"currency,attr"`
				Rate     string `xml:"rate,attr"`
			} `xml:"Cube"`
		} `xml:"Cube"`
	} `xml:"Cube"`
}

// parseXML reads the gesmes envelope of eurofxref-hist-90d.xml / eurofxref-daily.xml.
func parseXML(r io.Reader) (map[string][]fxport.Quote, error) {
	var env xmlEnvelope
	if err := xml.NewDecoder(r).Decode(&env); err != nil {
		return nil, fmt.Errorf("ecb: xml: %w", err)
	}
	out := map[string][]fxport.Quote{}
	for _, d := range env.Cube.Days {
		day, err := time.Parse(time.DateOnly, strings.TrimSpace(d.Time))
		if err != nil || day.Before(historyFloor) {
			continue
		}
		for _, q := range d.Rates {
			addQuote(out, q.Currency, day, q.Rate)
		}
	}
	if len(out) == 0 {
		return nil, errors.New("ecb: no rates in the file")
	}
	return out, nil
}

func addQuote(out map[string][]fxport.Quote, ccy string, day time.Time, raw string) {
	ccy = fxport.Normalize(ccy)
	if len(ccy) != 3 || strings.Trim(ccy, "ABCDEFGHIJKLMNOPQRSTUVWXYZ") != "" || ccy == "EUR" {
		return
	}
	v, err := decimal.NewFromString(strings.TrimSpace(raw))
	if err != nil || !v.IsPositive() {
		return
	}
	out[ccy] = append(out[ccy], fxport.Quote{Day: day, PerEUR: v})
}
