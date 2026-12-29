package ossie

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"unicode/utf8"

	"go.yaml.in/yaml/v3"
)

type Loader struct{}

func NewLoader() *Loader { return &Loader{} }

func (l *Loader) LoadFile(path string) (*Document, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read ossie model: %w", err)
	}
	return l.Load(b)
}

// DecodeError is a failure reported by the YAML decoder (also used for JSON).
// Line is the one-based line reported by the decoder, or zero when unavailable.
// This decoder does not expose a column for syntax/type errors.
type DecodeError struct {
	Line int
	Err  error
}

func (e *DecodeError) Error() string { return "decode ossie document: " + e.Err.Error() }
func (e *DecodeError) Unwrap() error { return e.Err }

func decoderErrorLine(err error, data []byte) int {
	// yaml.v3 exposes type diagnostics and parser messages, but not parser marks.
	// Recognize only the pinned decoder's leading line prefix, never a number
	// inside a user-supplied key, scalar, or additional diagnostic.
	message, syntaxPrefix := strings.CutPrefix(err.Error(), "yaml: ")
	var typeErr *yaml.TypeError
	if errors.As(err, &typeErr) {
		if len(typeErr.Errors) == 0 {
			return 0
		}
		message = typeErr.Errors[0]
	} else if !syntaxPrefix {
		return 0
	}
	rest, ok := strings.CutPrefix(message, "line ")
	digits, _, separator := strings.Cut(rest, ": ")
	if !ok || !separator || digits == "" || strings.IndexFunc(digits, func(r rune) bool { return r < '0' || r > '9' }) >= 0 {
		return 0
	}
	line, err := strconv.Atoi(digits)
	if err != nil || line < 1 {
		return 0
	}
	// The editor understands LF, CRLF and bare CR. If a stream can be split
	// differently by YAML and the editor, keep the file-only diagnostic.
	if !utf8.Valid(data) || bytes.Contains(data, []byte("\u0085")) ||
		bytes.Contains(data, []byte("\u2028")) || bytes.Contains(data, []byte("\u2029")) {
		return 0
	}
	lines := 1 + bytes.Count(data, []byte{'\n'}) + bytes.Count(data, []byte{'\r'}) - bytes.Count(data, []byte("\r\n"))
	if line > lines {
		return 0
	}
	return line
}

// Load decodes YAML or JSON into the schema-derived Ossie binding and then
// applies Metis semantic validation.
//
// KnownFields is intentionally enabled: the official Ossie schema uses
// additionalProperties=false for semantic objects. The one extensible object,
// AIContext, is represented as any and therefore retains arbitrary properties.
func (l *Loader) Load(data []byte) (*Document, error) {
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)

	var doc Document
	if err := dec.Decode(&doc); err != nil {
		return nil, &DecodeError{Line: decoderErrorLine(err, data), Err: err}
	}
	if err := ValidateDocument(&doc); err != nil {
		return nil, err
	}
	return &doc, nil
}
