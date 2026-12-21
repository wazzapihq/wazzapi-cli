package cli

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"text/tabwriter"

	"github.com/spf13/cobra"
	"github.com/wazzapihq/wazzapi-go"

	"github.com/wazzapihq/wazzapi-cli/internal/spec"
)

func (a *app) commandsCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "commands [group]",
		Short: "List every API operation as a CLI command",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			type row struct {
				Command     string `json:"command"`
				OperationID string `json:"operation_id"`
				Method      string `json:"method"`
				Path        string `json:"path"`
				Summary     string `json:"summary"`
			}
			var rows []row
			for _, op := range a.doc.Operations {
				if len(args) == 1 && op.Group != args[0] {
					continue
				}
				command := op.Group + " " + op.Name
				for _, name := range op.PathParams() {
					command += " <" + name + ">"
				}
				rows = append(rows, row{command, op.ID, op.Method, op.Path, firstSentence(op.Summary, op.Description)})
			}
			if len(rows) == 0 {
				return usageError{fmt.Errorf("unknown group %q", args[0])}
			}
			if !a.io.OutTTY {
				return a.writeValue(rows)
			}
			table := tabwriter.NewWriter(a.io.Out, 0, 0, 2, ' ', 0)
			fmt.Fprintln(table, "COMMAND\tMETHOD\tPATH")
			for _, r := range rows {
				fmt.Fprintf(table, "wazzapi %s\t%s\t%s\n", r.Command, r.Method, r.Path)
			}
			return table.Flush()
		},
	}
}

func (a *app) describeCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "describe <group> <name> | <operationId>",
		Short: "Show the parameters and request body schema of an operation",
		Args:  cobra.RangeArgs(1, 2),
		RunE: func(_ *cobra.Command, args []string) error {
			op, ok := a.doc.Find(args...)
			if !ok {
				return usageError{fmt.Errorf("unknown operation %q; run `wazzapi commands`", args)}
			}
			params := make([]map[string]any, 0, len(op.Params))
			for _, p := range op.Params {
				entry := map[string]any{"name": p.Name, "in": p.In, "required": p.Required, "schema": a.doc.Expand(p.Schema)}
				if p.In != "path" {
					entry["flag"] = "--" + flagName(p.Name)
				}
				if p.Description != "" {
					entry["description"] = p.Description
				}
				params = append(params, entry)
			}
			view := map[string]any{
				"command":      "wazzapi " + op.Group + " " + op.Name,
				"operation_id": op.ID,
				"method":       op.Method,
				"path":         op.Path,
				"summary":      op.Summary,
				"description":  op.Description,
				"parameters":   params,
			}
			if op.Body != nil {
				view["body"] = map[string]any{"content_type": op.Body.ContentType, "required": op.Body.Required, "schema": a.doc.Expand(op.Body.Schema)}
			}
			return a.writeValue(view)
		},
	}
}

func (a *app) schemaCommand() *cobra.Command {
	schema := &cobra.Command{Use: "schema", Short: "Manage the OpenAPI schema that defines the API commands", Args: noArgs}
	schema.AddCommand(&cobra.Command{
		Use:   "status",
		Short: "Show which OpenAPI schema the CLI uses",
		Args:  cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			return a.writeValue(map[string]any{"source": a.doc.Source, "operations": len(a.doc.Operations)})
		},
	})
	schema.AddCommand(&cobra.Command{
		Use:   "refresh",
		Short: "Download the public OpenAPI schema from the API and cache it",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			raw, err := a.fetchSchema(cmd.Context())
			if err != nil {
				return err
			}
			doc, err := spec.Parse(raw, "downloaded")
			if err != nil {
				return err
			}
			path, err := spec.CachePath()
			if err != nil {
				return err
			}
			if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
				return err
			}
			if err := os.WriteFile(path, raw, 0o600); err != nil {
				return err
			}
			return a.writeValue(map[string]any{"source": path, "operations": len(doc.Operations)})
		},
	})
	schema.AddCommand(&cobra.Command{
		Use:   "reset",
		Short: "Remove the cached schema and use the schema built into the CLI",
		Args:  cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			path, err := spec.CachePath()
			if err != nil {
				return err
			}
			if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
			return a.writeValue(map[string]any{"source": "embedded"})
		},
	})
	return schema
}

// fetchSchema downloads /api/v1/openapi.json through the SDK. The endpoint
// is public, so the request carries no credential.
func (a *app) fetchSchema(ctx context.Context) ([]byte, error) {
	client, err := a.sdk(nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(ctx, &wazzapi.Request{Method: http.MethodGet, Path: "/api/v1/openapi.json"})
	if err != nil {
		return nil, fmt.Errorf("download schema: %w", err)
	}
	return resp.Body, nil
}
