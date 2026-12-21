package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/wazzapihq/wazzapi-go"

	"github.com/wazzapihq/wazzapi-cli/internal/spec"
)

// reservedFlags are the operation flags that a generated parameter flag
// must not shadow. A body property with one of these names stays reachable
// through --field.
var reservedFlags = []string{"data", "field", "raw-field", "dry-run", "out", "help", "base-url", "api-key", "profile", "timeout", "version"}

type bindingKind int

const (
	bindQuery bindingKind = iota
	bindHeader
	bindBody
	bindFile
)

type binding struct {
	kind   bindingKind
	name   string
	flag   string
	schema spec.Schema
	array  bool
}

type operationFlags struct {
	data      string
	fields    []string
	rawFields []string
	dryRun    bool
	out       string
	bindings  []binding
}

func flagName(name string) string {
	return strings.Trim(strings.ToLower(strings.NewReplacer("_", "-", " ", "-", ".", "-").Replace(name)), "-")
}

func (a *app) operationCommand(op spec.Operation) *cobra.Command {
	pathParams := op.PathParams()
	use := op.Name
	for _, name := range pathParams {
		use += " <" + name + ">"
	}
	opts := &operationFlags{}
	cmd := &cobra.Command{
		Use:   use,
		Short: firstSentence(op.Summary, op.Description),
		Long:  strings.TrimSpace(op.Method + " " + op.Path + "\n\n" + strings.TrimSpace(op.Description) + "\n\nOperation ID: " + op.ID),
		Args: func(cmd *cobra.Command, args []string) error {
			if len(args) != len(pathParams) {
				return usageError{fmt.Errorf("%s needs %d argument(s) <%s>, got %d", cmd.CommandPath(), len(pathParams), strings.Join(pathParams, "> <"), len(args))}
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			return a.runOperation(cmd, op, opts, args)
		},
	}
	flags := cmd.Flags()
	taken := map[string]bool{}
	for _, name := range reservedFlags {
		taken[name] = true
	}
	for _, param := range op.Params {
		if param.In != "query" && param.In != "header" {
			continue
		}
		kind := bindQuery
		if param.In == "header" {
			kind = bindHeader
		}
		a.addBinding(flags, opts, taken, binding{kind: kind, name: param.Name, flag: flagName(param.Name), schema: a.doc.Resolve(param.Schema)}, param.Description, param.Required)
	}
	if op.Body != nil {
		body := a.doc.Resolve(op.Body.Schema)
		required := spec.Required(body)
		props := spec.Properties(body)
		names := make([]string, 0, len(props))
		for name := range props {
			names = append(names, name)
		}
		slices.Sort(names)
		for _, name := range names {
			schema := a.doc.Resolve(props[name])
			kind := bindBody
			if op.Body.ContentType == "multipart/form-data" && spec.IsBinary(schema) {
				kind = bindFile
			}
			if kind == bindBody && !scalarOrScalarArray(a.doc, schema) {
				continue
			}
			a.addBinding(flags, opts, taken, binding{kind: kind, name: name, flag: flagName(name), schema: schema}, spec.Description(schema), slices.Contains(required, name))
		}
		if op.Body.ContentType == "application/json" {
			flags.StringVar(&opts.data, "data", "", "JSON request body: inline JSON, @file, or - for stdin")
			flags.StringArrayVarP(&opts.fields, "field", "F", nil, "typed body field key=value (JSON literal when valid; dotted keys nest; @file reads a file)")
			flags.StringArrayVarP(&opts.rawFields, "raw-field", "f", nil, "string body field key=value (dotted keys nest)")
		}
	}
	flags.BoolVar(&opts.dryRun, "dry-run", false, "print the request without sending it")
	flags.StringVar(&opts.out, "out", "", "save the raw response body to a file")
	return cmd
}

func (a *app) addBinding(flags *pflag.FlagSet, opts *operationFlags, taken map[string]bool, b binding, description string, required bool) {
	if b.flag == "" || taken[b.flag] {
		return
	}
	taken[b.flag] = true
	usage := strings.TrimSpace(strings.SplitN(description, "\n", 2)[0])
	if b.kind == bindFile {
		usage = strings.TrimSpace("path of the file to upload. " + usage)
	}
	if required {
		usage = "(required) " + usage
	}
	b.array = spec.Type(b.schema) == "array"
	switch {
	case b.array:
		flags.StringArray(b.flag, nil, usage+" (repeat the flag for more values)")
	case spec.Type(b.schema) == "boolean":
		flags.String(b.flag, "", usage+" (use --"+b.flag+"=false to disable)")
		flags.Lookup(b.flag).NoOptDefVal = "true"
	default:
		flags.String(b.flag, "", usage)
	}
	opts.bindings = append(opts.bindings, b)
}

func scalarOrScalarArray(doc *spec.Document, schema spec.Schema) bool {
	switch spec.Type(schema) {
	case "string", "integer", "number", "boolean":
		return true
	case "array":
		items, _ := schema["items"].(spec.Schema)
		switch spec.Type(doc.Resolve(items)) {
		case "string", "integer", "number", "boolean":
			return true
		}
	}
	return false
}

func (a *app) runOperation(cmd *cobra.Command, op spec.Operation, opts *operationFlags, args []string) error {
	path := op.Path
	for i, name := range op.PathParams() {
		segment, err := wazzapi.PathSegment(name, args[i])
		if err != nil {
			return usageError{err}
		}
		path = strings.Replace(path, "{"+name+"}", segment, 1)
	}

	req := &wazzapi.Request{Method: op.Method, Path: path, Query: url.Values{}, Header: http.Header{"Accept": {"application/json, */*;q=0.5"}}}
	typedBody := map[string]any{}
	files := map[string]string{}
	for _, b := range opts.bindings {
		flag := cmd.Flags().Lookup(b.flag)
		if !flag.Changed {
			continue
		}
		values := []string{flag.Value.String()}
		if b.array {
			values, _ = cmd.Flags().GetStringArray(b.flag)
		}
		switch b.kind {
		case bindQuery:
			req.Query[b.name] = values
		case bindHeader:
			req.Header[http.CanonicalHeaderKey(b.name)] = values
		case bindFile:
			files[b.name] = values[0]
		case bindBody:
			value, err := convertFlag(a.doc, b, values)
			if err != nil {
				return usageError{err}
			}
			typedBody[b.name] = value
		}
	}
	for _, param := range op.Params {
		if !param.Required || param.In == "path" {
			continue
		}
		present := req.Query.Has(param.Name)
		if param.In == "header" {
			present = req.Header.Get(param.Name) != ""
		}
		if !present {
			return usageError{fmt.Errorf("missing required flag --%s", flagName(param.Name))}
		}
	}

	if op.Body != nil {
		var err error
		switch op.Body.ContentType {
		case "application/json":
			req.Body, err = a.jsonBody(op, opts, typedBody)
			req.ContentType = "application/json"
		default:
			req.Body, req.ContentType, err = a.multipartBody(op, typedBody, files)
		}
		if err != nil {
			return err
		}
	}

	if opts.dryRun {
		client, err := a.sdk(nil)
		if err != nil {
			return err
		}
		return a.writeValue(dryRunView(client.URL(req.Path, req.Query), req))
	}
	resp, err := a.send(cmd.Context(), req)
	if err != nil {
		return err
	}
	return a.writeResponse(resp, opts.out)
}

// jsonBody merges --data < --field/--raw-field < typed property flags and
// checks the required top-level properties. The engine stays the final
// validator.
func (a *app) jsonBody(op spec.Operation, opts *operationFlags, typed map[string]any) ([]byte, error) {
	var body any
	if opts.data != "" {
		raw, err := a.readSource(opts.data)
		if err != nil {
			return nil, usageError{fmt.Errorf("--data: %w", err)}
		}
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.UseNumber()
		if err := decoder.Decode(&body); err != nil {
			return nil, usageError{fmt.Errorf("--data is not valid JSON: %w", err)}
		}
	}
	if len(opts.fields)+len(opts.rawFields)+len(typed) > 0 {
		if body == nil {
			body = map[string]any{}
		}
		object, ok := body.(map[string]any)
		if !ok {
			return nil, usageError{fmt.Errorf("--field and property flags need a JSON object body, but --data is not an object")}
		}
		for _, entry := range opts.fields {
			if err := a.setField(object, entry, true); err != nil {
				return nil, err
			}
		}
		for _, entry := range opts.rawFields {
			if err := a.setField(object, entry, false); err != nil {
				return nil, err
			}
		}
		for k, v := range typed {
			object[k] = v
		}
	}
	if body == nil {
		if !op.Body.Required {
			return nil, nil
		}
		body = map[string]any{}
	}
	if object, ok := body.(map[string]any); ok {
		var missing []string
		for _, name := range spec.Required(a.doc.Resolve(op.Body.Schema)) {
			if _, ok := object[name]; !ok {
				missing = append(missing, name)
			}
		}
		if len(missing) > 0 {
			return nil, usageError{fmt.Errorf("missing required body field(s): %s; pass them as flags, --field, or --data", strings.Join(missing, ", "))}
		}
	}
	return json.Marshal(body)
}

func (a *app) setField(object map[string]any, entry string, typed bool) error {
	key, raw, ok := strings.Cut(entry, "=")
	if !ok || key == "" {
		return usageError{fmt.Errorf("field %q must look like key=value", entry)}
	}
	var value any = raw
	if typed {
		if strings.HasPrefix(raw, "@") {
			content, err := a.readSource(raw)
			if err != nil {
				return usageError{fmt.Errorf("field %s: %w", key, err)}
			}
			value = string(content)
		} else {
			decoder := json.NewDecoder(strings.NewReader(raw))
			decoder.UseNumber()
			var parsed any
			if decoder.Decode(&parsed) == nil && !decoder.More() {
				value = parsed
			}
		}
	}
	parts := strings.Split(key, ".")
	target := object
	for _, part := range parts[:len(parts)-1] {
		next, ok := target[part].(map[string]any)
		if !ok {
			next = map[string]any{}
			target[part] = next
		}
		target = next
	}
	target[parts[len(parts)-1]] = value
	return nil
}

// readSource reads "@file", "-" (stdin), or returns the inline value.
func (a *app) readSource(value string) ([]byte, error) {
	switch {
	case value == "-" || value == "@-":
		return io.ReadAll(a.io.In)
	case strings.HasPrefix(value, "@"):
		return os.ReadFile(strings.TrimPrefix(value, "@"))
	}
	return []byte(value), nil
}

func convertFlag(doc *spec.Document, b binding, values []string) (any, error) {
	if !b.array {
		return convertScalar(b.flag, spec.Type(b.schema), values[0])
	}
	items, _ := b.schema["items"].(spec.Schema)
	itemType := spec.Type(doc.Resolve(items))
	out := make([]any, 0, len(values))
	for _, value := range values {
		converted, err := convertScalar(b.flag, itemType, value)
		if err != nil {
			return nil, err
		}
		out = append(out, converted)
	}
	return out, nil
}

func convertScalar(flag, kind, value string) (any, error) {
	switch kind {
	case "integer":
		if _, err := strconv.ParseInt(value, 10, 64); err != nil {
			return nil, fmt.Errorf("--%s must be an integer, got %q", flag, value)
		}
		return json.Number(value), nil
	case "number":
		if _, err := strconv.ParseFloat(value, 64); err != nil {
			return nil, fmt.Errorf("--%s must be a number, got %q", flag, value)
		}
		return json.Number(value), nil
	case "boolean":
		parsed, err := strconv.ParseBool(value)
		if err != nil {
			return nil, fmt.Errorf("--%s must be true or false, got %q", flag, value)
		}
		return parsed, nil
	}
	return value, nil
}

func (a *app) multipartBody(op spec.Operation, fields map[string]any, files map[string]string) ([]byte, string, error) {
	var buf bytes.Buffer
	writer := multipart.NewWriter(&buf)
	for name, value := range fields {
		if err := writer.WriteField(name, fmt.Sprint(value)); err != nil {
			return nil, "", err
		}
	}
	for name, path := range files {
		file, err := os.Open(path)
		if err != nil {
			return nil, "", usageError{fmt.Errorf("--%s: %w", flagName(name), err)}
		}
		part, err := writer.CreateFormFile(name, filepath.Base(path))
		if err == nil {
			_, err = io.Copy(part, file)
		}
		file.Close()
		if err != nil {
			return nil, "", err
		}
	}
	for _, name := range spec.Required(a.doc.Resolve(op.Body.Schema)) {
		_, isField := fields[name]
		_, isFile := files[name]
		if !isField && !isFile {
			return nil, "", usageError{fmt.Errorf("missing required flag --%s", flagName(name))}
		}
	}
	if err := writer.Close(); err != nil {
		return nil, "", err
	}
	return buf.Bytes(), writer.FormDataContentType(), nil
}

func dryRunView(endpoint string, req *wazzapi.Request) map[string]any {
	headers := map[string]string{"Authorization": "Bearer [REDACTED]"}
	for k := range req.Header {
		headers[k] = req.Header.Get(k)
	}
	if req.ContentType != "" {
		headers["Content-Type"] = req.ContentType
	}
	view := map[string]any{"method": req.Method, "url": endpoint, "headers": headers}
	switch {
	case req.Body == nil:
	case req.ContentType == "application/json":
		view["body"] = json.RawMessage(req.Body)
	default:
		view["body_bytes"] = len(req.Body)
	}
	return view
}

func firstSentence(summary, description string) string {
	if summary != "" {
		return summary
	}
	line := strings.TrimSpace(strings.SplitN(strings.TrimSpace(description), "\n", 2)[0])
	if sentence, _, ok := strings.Cut(line, ". "); ok {
		return sentence + "."
	}
	return line
}
