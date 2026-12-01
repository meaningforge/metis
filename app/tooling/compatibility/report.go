// Package compatibility checks standalone semantic models against pinned upstream schemas.
package compatibility

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/json"
	"fmt"
	"io"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/meaningforge/metis/ossie"
	"go.yaml.in/yaml/v3"
)

//go:embed schemas/*.json
var schemas embed.FS

var revisions = map[string]string{
	"0.1.1":      "faf581054dcf7964d5fe0ceae7d6f415c8ce32a5",
	"0.2.0.dev0": "88e0011148283302c9a04cd0287e00e0b9d87354",
	"0.3.0.dev0": "9628b7203ea944134e6ae3b62dacecc60ed6bb42",
}

type MigrationCheck struct {
	Target string `json:"target"`
	Status string `json:"status"`
	Detail string `json:"detail,omitempty"`
}

type Report struct {
	Migration            *MigrationCheck `json:"migration,omitempty"`
	ProducerSourceSHA256 string          `json:"producer_source_sha256,omitempty"`
	ReportVersion        int             `json:"report_version"`
	InputSHA256          string          `json:"input_sha256"`
	Version              string          `json:"declared_version,omitempty"`
	Revision             string          `json:"schema_revision,omitempty"`
	Schema               string          `json:"core_schema"`
	Load                 string          `json:"metis_load"`
	ConversionLoss       string          `json:"producer_loss"`
	Execution            string          `json:"execution"`
	Queries              []QueryCheck    `json:"queries,omitempty"`
	Findings             []Finding       `json:"findings,omitempty"`
}

type QueryCheck struct {
	Dialect string `json:"dialect"`
	Status  string `json:"compile"`
	Detail  string `json:"detail,omitempty"`
}

type Finding struct {
	Code   string `json:"code"`
	Detail string `json:"detail,omitempty"`
	Asset  string `json:"asset,omitempty"`
}

func (r *Report) add(code string, err error) {
	r.Findings = append(r.Findings, Finding{Code: code, Detail: err.Error()})
}

// Inspect evaluates the standalone core schema and the production loader independently.
// A successful load is not evidence that arbitrary queries compile.
func Inspect(raw []byte) (Report, *ossie.Document, error) {
	r := Report{ReportVersion: 1, InputSHA256: fmt.Sprintf("%x", sha256.Sum256(raw)), Schema: "not_checked", Load: "not_checked", Execution: "not_run", ConversionLoss: "unknown"}
	decoder := yaml.NewDecoder(bytes.NewReader(raw))
	var obj map[string]any
	if err := decoder.Decode(&obj); err != nil {
		r.add("INVALID_DOCUMENT", err)
		return r, nil, nil
	}
	if err := decoder.Decode(new(yaml.Node)); err != io.EOF {
		r.add("INVALID_DOCUMENT", fmt.Errorf("expected exactly one document"))
		return r, nil, nil
	}
	r.Version, _ = obj["version"].(string)
	r.Revision = revisions[r.Version]
	if r.Revision == "" {
		r.add("UNKNOWN_VERSION", fmt.Errorf("no pinned schema for declared version"))
		return r, nil, nil
	}
	schemaBytes, err := schemas.ReadFile("schemas/" + r.Version + ".json")
	if err != nil {
		return r, nil, err
	}
	var schema jsonschema.Schema
	if err = json.Unmarshal(schemaBytes, &schema); err != nil {
		return r, nil, err
	}
	resolved, err := schema.Resolve(nil)
	if err != nil {
		return r, nil, err
	}
	if err = resolved.Validate(obj); err != nil {
		r.Schema = "failed"
		r.add("CORE_SCHEMA_INVALID", err)
	} else {
		r.Schema = "passed"
	}
	if r.Version != ossie.SupportedSpecVersion {
		r.Load = "unsupported_version"
		return r, nil, nil
	}
	doc, err := ossie.NewLoader().Load(raw)
	if err != nil {
		r.Load = "failed"
		r.add("METIS_LOAD_FAILED", err)
		return r, nil, nil
	}
	r.Load = "passed"
	return r, doc, nil
}
