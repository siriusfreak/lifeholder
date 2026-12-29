package export

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"strings"
)

// schemaJSON is schema/export-v1.schema.json: the layout of manifest.json and of every table's JSON file,
// so the archive can be read (and checked) without lifeholder.
const schemaJSON = `{
  "$schema": "https://json-schema.org/draft/2020-12/schema",
  "$id": "https://lifeholder.local/schema/export-v1.schema.json",
  "title": "lifeholder export, schema_version 1",
  "description": "manifest.json is a Manifest; every <table>.json named in manifest.tables[].json is a Table.",
  "$defs": {
    "ColumnType": {"enum": ["text", "date", "datetime", "money", "number", "integer", "boolean", "uuid", "list"]},
    "File": {
      "type": "object",
      "required": ["path", "size", "sha256"],
      "properties": {
        "path": {"type": "string"},
        "size": {"type": "integer", "minimum": 0},
        "sha256": {"type": "string", "pattern": "^[0-9a-f]{64}$"}
      }
    },
    "Manifest": {
      "type": "object",
      "required": ["schema_version", "format", "generated_at", "preset", "lang", "person", "include_household",
        "include_mail", "include_files", "csv", "tables", "documents", "summaries", "files", "skipped"],
      "properties": {
        "schema_version": {"const": 1},
        "format": {"const": "lifeholder-export"},
        "generated_at": {"type": "string", "format": "date-time"},
        "preset": {"enum": ["full", "tax_advisor"]},
        "tax_year": {"type": ["integer", "null"]},
        "lang": {"enum": ["de", "en", "ru"]},
        "person": {"type": "string"},
        "partner": {"type": "string", "description": "The other member's name in a household of two; deprecated: members."},
        "members": {
          "type": "array",
          "description": "The household's members in member order; owner is the value of the owner column on their rows.",
          "items": {
            "type": "object",
            "required": ["id", "name", "owner", "me"],
            "properties": {
              "id": {"type": "string"},
              "name": {"type": "string"},
              "owner": {"type": "string"},
              "me": {"type": "boolean"}
            }
          }
        },
        "include_household": {"type": "boolean"},
        "include_mail": {"type": "boolean"},
        "include_files": {"type": "boolean"},
        "csv": {
          "type": "object",
          "required": ["delimiter", "encoding", "decimal_separator", "header"],
          "properties": {
            "delimiter": {"const": ";"},
            "encoding": {"type": "string"},
            "decimal_separator": {"enum": [",", "."]},
            "header": {"type": "boolean"}
          }
        },
        "tables": {
          "type": "array",
          "items": {
            "type": "object",
            "required": ["name", "title", "csv", "json", "rows", "columns"],
            "properties": {
              "name": {"type": "string"},
              "title": {"type": "string"},
              "csv": {"type": "string"},
              "json": {"type": "string"},
              "rows": {"type": "integer", "minimum": 0},
              "columns": {
                "type": "array",
                "items": {
                  "type": "object",
                  "required": ["key", "type", "label"],
                  "properties": {
                    "key": {"type": "string"},
                    "type": {"$ref": "#/$defs/ColumnType"},
                    "label": {"type": "string"}
                  }
                }
              }
            }
          }
        },
        "documents": {
          "type": "object",
          "required": ["index", "count", "files", "bytes"],
          "properties": {
            "index": {"type": "string"},
            "count": {"type": "integer"},
            "files": {"type": "integer"},
            "bytes": {"type": "integer"}
          }
        },
        "summaries": {"type": "array", "items": {"$ref": "#/$defs/File"}},
        "files": {"type": "array", "items": {"$ref": "#/$defs/File"}},
        "skipped": {
          "type": "array",
          "items": {
            "type": "object",
            "required": ["kind", "reason"],
            "properties": {
              "kind": {"type": "string"},
              "id": {"type": "string"},
              "title": {"type": "string"},
              "reason": {"enum": ["too_large", "unreadable", "mail", "source", "summary", "files_off", "household", "limit"]}
            }
          }
        }
      }
    },
    "Table": {
      "type": "object",
      "required": ["schema_version", "table", "columns", "rows"],
      "properties": {
        "schema_version": {"const": 1},
        "table": {"type": "string"},
        "columns": {"type": "array", "items": {"type": "string"}},
        "rows": {
          "type": "array",
          "items": {
            "type": "object",
            "description": "One record; keys are the columns. money and number values are decimal strings, date is YYYY-MM-DD, datetime RFC 3339, null is unknown.",
            "additionalProperties": {"type": ["string", "number", "boolean", "null", "array"]}
          }
        }
      }
    }
  },
  "oneOf": [{"$ref": "#/$defs/Manifest"}, {"$ref": "#/$defs/Table"}]
}
`

// Archive is an export read back: the manifest and every table's rows.
type Archive struct {
	Manifest Manifest
	Tables   map[string][]map[string]any
	// CSVRows counts each table's CSV data rows (without the header).
	CSVRows map[string]int
	Files   map[string]bool
}

// ReadArchive reads and checks an export without lifeholder's database: the schema version, every
// file's SHA-256 and size, every table's JSON (columns as declared, one object per row) and its CSV
// (same row count, header width). It is the restore-readability check of the tests and a starting point
// for importing an archive elsewhere.
func ReadArchive(r io.ReaderAt, size int64) (Archive, error) {
	zr, err := zip.NewReader(r, size)
	if err != nil {
		return Archive{}, err
	}
	files := map[string]*zip.File{}
	for _, f := range zr.File {
		if strings.Contains(f.Name, "..") || strings.HasPrefix(f.Name, "/") {
			return Archive{}, fmt.Errorf("export: unsafe path %q", f.Name)
		}
		files[f.Name] = f
	}
	read := func(name string) ([]byte, error) {
		f := files[name]
		if f == nil {
			return nil, fmt.Errorf("export: %s missing", name)
		}
		rc, err := f.Open()
		if err != nil {
			return nil, err
		}
		defer rc.Close()
		return io.ReadAll(rc)
	}
	raw, err := read(ManifestPath)
	if err != nil {
		return Archive{}, err
	}
	var probe struct {
		SchemaVersion int `json:"schema_version"`
	}
	if err := json.Unmarshal(raw, &probe); err != nil {
		return Archive{}, fmt.Errorf("export: manifest: %w", err)
	}
	if probe.SchemaVersion < 1 || probe.SchemaVersion > SchemaVersion {
		return Archive{}, fmt.Errorf("export: schema_version %d is not supported (this reader knows %d)", probe.SchemaVersion, SchemaVersion)
	}
	a := Archive{Tables: map[string][]map[string]any{}, CSVRows: map[string]int{}, Files: map[string]bool{}}
	if err := json.Unmarshal(raw, &a.Manifest); err != nil {
		return Archive{}, fmt.Errorf("export: manifest: %w", err)
	}
	for _, mf := range a.Manifest.Files {
		data, err := read(mf.Path)
		if err != nil {
			return Archive{}, err
		}
		sum := sha256.Sum256(data)
		if hex.EncodeToString(sum[:]) != mf.SHA256 || int64(len(data)) != mf.Size {
			return Archive{}, fmt.Errorf("export: %s: checksum or size differs from the manifest", mf.Path)
		}
		a.Files[mf.Path] = true
	}
	for name := range files {
		if name != ManifestPath && !a.Files[name] {
			return Archive{}, fmt.Errorf("export: %s is not in the manifest", name)
		}
	}
	for _, tb := range a.Manifest.Tables {
		raw, err := read(tb.JSON)
		if err != nil {
			return Archive{}, err
		}
		var tf struct {
			SchemaVersion int              `json:"schema_version"`
			Table         string           `json:"table"`
			Columns       []string         `json:"columns"`
			Rows          []map[string]any `json:"rows"`
		}
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.UseNumber()
		if err := dec.Decode(&tf); err != nil {
			return Archive{}, fmt.Errorf("export: %s: %w", tb.JSON, err)
		}
		if tf.SchemaVersion != a.Manifest.SchemaVersion || tf.Table != tb.Name || len(tf.Rows) != tb.Rows ||
			len(tf.Columns) != len(tb.Columns) {
			return Archive{}, fmt.Errorf("export: %s does not match the manifest", tb.JSON)
		}
		for i, c := range tb.Columns {
			if tf.Columns[i] != c.Key {
				return Archive{}, fmt.Errorf("export: %s: column %d is %q, manifest says %q", tb.JSON, i, tf.Columns[i], c.Key)
			}
		}
		for i, row := range tf.Rows {
			if len(row) != len(tb.Columns) {
				return Archive{}, fmt.Errorf("export: %s: row %d has %d keys", tb.JSON, i, len(row))
			}
			for _, c := range tb.Columns {
				if _, ok := row[c.Key]; !ok {
					return Archive{}, fmt.Errorf("export: %s: row %d lacks %q", tb.JSON, i, c.Key)
				}
			}
		}
		a.Tables[tb.Name] = tf.Rows
		craw, err := read(tb.CSV)
		if err != nil {
			return Archive{}, err
		}
		cr := csv.NewReader(bytes.NewReader(bytes.TrimPrefix(craw, []byte("\uFEFF"))))
		cr.Comma = ';'
		recs, err := cr.ReadAll()
		if err != nil {
			return Archive{}, fmt.Errorf("export: %s: %w", tb.CSV, err)
		}
		if len(recs) == 0 || len(recs[0]) != len(tb.Columns) {
			return Archive{}, fmt.Errorf("export: %s: header does not match the manifest", tb.CSV)
		}
		a.CSVRows[tb.Name] = len(recs) - 1
		if len(recs)-1 != tb.Rows {
			return Archive{}, fmt.Errorf("export: %s: %d rows, manifest says %d", tb.CSV, len(recs)-1, tb.Rows)
		}
	}
	return a, nil
}
