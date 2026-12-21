// Package spec turns the WazzAPI public OpenAPI document into CLI
// operations. The embedded snapshot is the default source. A schema that
// `wazzapi schema refresh` saved to the cache directory replaces it, so new
// public /api/v1 endpoints get commands without a CLI release.
package spec

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

//go:embed openapi.json
var embedded []byte

type Schema = map[string]any

type Param struct {
	Name        string
	In          string
	Required    bool
	Description string
	Schema      Schema
}

type Body struct {
	ContentType string
	Required    bool
	Schema      Schema
}

type Operation struct {
	ID          string
	Group       string
	Name        string
	Method      string
	Path        string
	Summary     string
	Description string
	Params      []Param
	Body        *Body
}

type Document struct {
	Source     string
	Operations []Operation
	schemas    map[string]Schema
}

// CachePath is the location that `schema refresh` writes and Load reads.
func CachePath() (string, error) {
	if dir := os.Getenv("WAZZAPI_CACHE_DIR"); dir != "" {
		return filepath.Join(dir, "openapi.json"), nil
	}
	dir, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "wazzapi", "openapi.json"), nil
}

// Load reads the cached schema when one exists, else the embedded snapshot.
func Load() (*Document, error) {
	if path, err := CachePath(); err == nil {
		if raw, err := os.ReadFile(path); err == nil {
			if doc, err := Parse(raw, path); err == nil {
				return doc, nil
			}
		}
	}
	return Parse(embedded, "embedded")
}

type rawDocument struct {
	Paths      map[string]map[string]json.RawMessage `json:"paths"`
	Components struct {
		Schemas map[string]Schema `json:"schemas"`
	} `json:"components"`
}

type rawOperation struct {
	OperationID string   `json:"operationId"`
	Summary     string   `json:"summary"`
	Description string   `json:"description"`
	Tags        []string `json:"tags"`
	Parameters  []struct {
		Name        string `json:"name"`
		In          string `json:"in"`
		Required    bool   `json:"required"`
		Description string `json:"description"`
		Schema      Schema `json:"schema"`
	} `json:"parameters"`
	RequestBody *struct {
		Required bool `json:"required"`
		Content  map[string]struct {
			Schema Schema `json:"schema"`
		} `json:"content"`
	} `json:"requestBody"`
}

var httpMethods = []string{"get", "post", "put", "patch", "delete"}

// Parse builds the operation list. Only /api/v1 paths become commands, and
// the Authorization header parameter is dropped because the CLI owns it.
func Parse(raw []byte, source string) (*Document, error) {
	var doc rawDocument
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("decode openapi schema: %w", err)
	}
	if len(doc.Paths) == 0 {
		return nil, fmt.Errorf("openapi schema from %s has no paths", source)
	}
	out := &Document{Source: source, schemas: doc.Components.Schemas}
	for path, item := range doc.Paths {
		if !strings.HasPrefix(path, "/api/v1/") {
			continue
		}
		for _, method := range httpMethods {
			rawOp, ok := item[method]
			if !ok {
				continue
			}
			var op rawOperation
			if err := json.Unmarshal(rawOp, &op); err != nil {
				return nil, fmt.Errorf("decode %s %s: %w", strings.ToUpper(method), path, err)
			}
			out.Operations = append(out.Operations, buildOperation(path, method, op))
		}
	}
	if err := assignNames(out.Operations); err != nil {
		return nil, err
	}
	slices.SortFunc(out.Operations, func(a, b Operation) int {
		return strings.Compare(a.Group+" "+a.Name, b.Group+" "+b.Name)
	})
	return out, nil
}

func buildOperation(path, method string, op rawOperation) Operation {
	group := "misc"
	if len(op.Tags) > 0 {
		group = kebab(op.Tags[0])
	}
	params := make([]Param, 0, len(op.Parameters))
	for _, p := range op.Parameters {
		if p.In == "header" && strings.EqualFold(p.Name, "Authorization") {
			continue
		}
		params = append(params, Param{Name: p.Name, In: p.In, Required: p.Required || p.In == "path", Description: p.Description, Schema: p.Schema})
	}
	var body *Body
	if op.RequestBody != nil {
		for _, contentType := range []string{"application/json", "multipart/form-data", "application/x-www-form-urlencoded"} {
			if content, ok := op.RequestBody.Content[contentType]; ok {
				body = &Body{ContentType: contentType, Required: op.RequestBody.Required, Schema: content.Schema}
				break
			}
		}
	}
	return Operation{
		ID:          op.OperationID,
		Group:       group,
		Method:      strings.ToUpper(method),
		Path:        path,
		Summary:     op.Summary,
		Description: op.Description,
		Params:      params,
		Body:        body,
	}
}

var (
	nonWord  = regexp.MustCompile(`[^A-Za-z0-9]+`)
	wordChar = regexp.MustCompile(`\W`)
)

// assignNames derives `<group> <name>` from the FastAPI handler name inside
// the generated operationId, for example list_contacts_api_v1_contacts_get
// becomes `contacts list`. The group noun and filler suffixes are dropped.
// A name that collides inside its group keeps the full handler name.
func assignNames(ops []Operation) error {
	for i := range ops {
		ops[i].Name = shortName(ops[i])
	}
	seen := map[string]int{}
	for _, op := range ops {
		seen[op.Group+" "+op.Name]++
	}
	for i, op := range ops {
		if seen[op.Group+" "+op.Name] > 1 {
			ops[i].Name = kebab(handlerName(op))
		}
	}
	unique := map[string]string{}
	for _, op := range ops {
		key := op.Group + " " + op.Name
		if other, ok := unique[key]; ok {
			return fmt.Errorf("operations %s and %s both map to command %q", other, op.ID, key)
		}
		unique[key] = op.ID
	}
	return nil
}

func handlerName(op Operation) string {
	// FastAPI builds the ID as name + path + "_" + method, with every
	// non-word character replaced by "_" one by one.
	suffix := wordChar.ReplaceAllString(op.Path, "_") + "_" + strings.ToLower(op.Method)
	if name, ok := strings.CutSuffix(op.ID, suffix); ok && name != "" {
		return name
	}
	if op.ID != "" {
		return op.ID
	}
	return strings.ToLower(op.Method) + "_" + op.Path
}

func shortName(op Operation) string {
	tokens := strings.Split(strings.ToLower(nonWord.ReplaceAllString(handlerName(op), "_")), "_")
	plural := strings.Split(strings.ReplaceAll(op.Group, "-", "_"), "_")
	for _, noun := range [][]string{plural, singular(plural)} {
		if rest, ok := removeSequence(tokens, noun); ok && len(rest) > 0 {
			tokens = rest
			break
		}
	}
	for len(tokens) > 1 && slices.Contains([]string{"route", "endpoint"}, tokens[len(tokens)-1]) {
		tokens = tokens[:len(tokens)-1]
	}
	return kebab(strings.Join(tokens, "_"))
}

func singular(tokens []string) []string {
	last := tokens[len(tokens)-1]
	switch {
	case strings.HasSuffix(last, "ies"):
		last = strings.TrimSuffix(last, "ies") + "y"
	case strings.HasSuffix(last, "s"):
		last = strings.TrimSuffix(last, "s")
	}
	return append(slices.Clone(tokens[:len(tokens)-1]), last)
}

func removeSequence(tokens, seq []string) ([]string, bool) {
	for i := 0; i+len(seq) <= len(tokens); i++ {
		if slices.Equal(tokens[i:i+len(seq)], seq) {
			return append(slices.Clone(tokens[:i]), tokens[i+len(seq):]...), true
		}
	}
	return nil, false
}

func kebab(value string) string {
	return strings.Trim(strings.ToLower(nonWord.ReplaceAllString(value, "-")), "-")
}

// Find returns the operation for an operationId or a "group name" pair.
func (d *Document) Find(ref ...string) (Operation, bool) {
	key := strings.Join(ref, " ")
	for _, op := range d.Operations {
		if op.ID == key || op.Group+" "+op.Name == key {
			return op, true
		}
	}
	return Operation{}, false
}

// Resolve follows a local $ref and unwraps the Optional[T] pattern
// (anyOf [T, null]) that Pydantic emits, so callers see the concrete type.
func (d *Document) Resolve(schema Schema) Schema {
	for range 16 {
		if ref, ok := schema["$ref"].(string); ok {
			target, found := d.schemas[strings.TrimPrefix(ref, "#/components/schemas/")]
			if !found {
				return schema
			}
			schema = target
			continue
		}
		variants, ok := schema["anyOf"].([]any)
		if !ok {
			return schema
		}
		concrete := make([]Schema, 0, len(variants))
		for _, variant := range variants {
			if v, ok := variant.(Schema); ok && v["type"] != "null" {
				concrete = append(concrete, v)
			}
		}
		if len(concrete) != 1 {
			return schema
		}
		merged := Schema{}
		for k, v := range concrete[0] {
			merged[k] = v
		}
		for _, k := range []string{"description", "title", "default"} {
			if v, ok := schema[k]; ok {
				merged[k] = v
			}
		}
		schema = merged
	}
	return schema
}

// Expand inlines every local $ref so `describe` prints a self-contained schema.
func (d *Document) Expand(schema any) any {
	return d.expand(schema, map[string]bool{})
}

func (d *Document) expand(value any, active map[string]bool) any {
	switch v := value.(type) {
	case Schema:
		if ref, ok := v["$ref"].(string); ok {
			name := strings.TrimPrefix(ref, "#/components/schemas/")
			target, found := d.schemas[name]
			if !found || active[name] {
				return v
			}
			active[name] = true
			defer delete(active, name)
			return d.expand(target, active)
		}
		out := make(Schema, len(v))
		for k, item := range v {
			out[k] = d.expand(item, active)
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = d.expand(item, active)
		}
		return out
	}
	return value
}

// Type returns the JSON type of a resolved schema, or "" when it is mixed.
func Type(schema Schema) string {
	t, _ := schema["type"].(string)
	return t
}

// IsBinary reports a multipart file part.
func IsBinary(schema Schema) bool {
	return schema["format"] == "binary" || schema["contentMediaType"] == "application/octet-stream"
}

func Required(schema Schema) []string {
	list, _ := schema["required"].([]any)
	out := make([]string, 0, len(list))
	for _, item := range list {
		if s, ok := item.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

func Properties(schema Schema) map[string]Schema {
	props, _ := schema["properties"].(Schema)
	out := make(map[string]Schema, len(props))
	for k, v := range props {
		if s, ok := v.(Schema); ok {
			out[k] = s
		}
	}
	return out
}

func Description(schema Schema) string {
	if d, ok := schema["description"].(string); ok {
		return d
	}
	t, _ := schema["title"].(string)
	return t
}

// PathParams returns path parameter names in URL order.
func (o Operation) PathParams() []string {
	var names []string
	for _, segment := range strings.Split(o.Path, "/") {
		if strings.HasPrefix(segment, "{") && strings.HasSuffix(segment, "}") {
			names = append(names, strings.Trim(segment, "{}"))
		}
	}
	return names
}
