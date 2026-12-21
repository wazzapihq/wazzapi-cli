// Package cli builds the wazzapi command tree. Static commands cover login,
// discovery, and schema management. Every public /api/v1 operation in the
// OpenAPI document becomes a `wazzapi <group> <name>` command, so the CLI
// exposes the same public surface as the API and apps/mcp-go, without
// admin or internal routes.
package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"runtime/debug"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/wazzapihq/wazzapi-go"

	"github.com/wazzapihq/wazzapi-cli/internal/auth"
	"github.com/wazzapihq/wazzapi-cli/internal/spec"
)

// Version is set by the release build (-ldflags -X). A `go install` build
// reads the module version from the build info instead.
var Version = ""

func init() {
	if Version != "" {
		return
	}
	Version = "dev"
	if info, ok := debug.ReadBuildInfo(); ok && info.Main.Version != "" && info.Main.Version != "(devel)" {
		Version = strings.TrimPrefix(info.Main.Version, "v")
	}
}

const DefaultBaseURL = "https://api.wazzapi.com"

type IO struct {
	In     io.Reader
	Out    io.Writer
	Err    io.Writer
	OutTTY bool
	ErrTTY bool
}

type app struct {
	io      IO
	doc     *spec.Document
	baseURL string
	apiKey  string
	profile string
	timeout time.Duration
}

// Run executes the CLI and returns the process exit code.
func Run(ctx context.Context, args []string, streams IO) int {
	doc, err := spec.Load()
	if err != nil {
		fmt.Fprintln(streams.Err, "wazzapi:", err)
		return ExitError
	}
	a := &app{io: streams, doc: doc}
	root := a.rootCommand()
	root.SetArgs(a.rewriteCall(args))
	root.SetIn(streams.In)
	root.SetOut(streams.Out)
	root.SetErr(streams.Err)
	err = root.ExecuteContext(ctx)
	if err == nil {
		return ExitOK
	}
	return a.report(err)
}

func (a *app) rootCommand() *cobra.Command {
	root := &cobra.Command{
		Use:           "wazzapi",
		Short:         "Control WazzAPI from the command line",
		Long:          "wazzapi controls the WazzAPI public API: devices, messages, conversations, contacts, groups, campaigns, templates, webhooks, and more.\n\nAuthenticate with `wazzapi auth login` (OAuth 2.1) or an API key in WAZZAPI_API_KEY. Run `wazzapi commands` to list every API operation.",
		Version:       Version,
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	root.SetFlagErrorFunc(func(_ *cobra.Command, err error) error { return usageError{err} })
	flags := root.PersistentFlags()
	flags.StringVar(&a.baseURL, "base-url", "", "WazzAPI API base URL (env WAZZAPI_API_BASE_URL, default "+DefaultBaseURL+")")
	flags.StringVar(&a.apiKey, "api-key", "", "WazzAPI API key for this command (env WAZZAPI_API_KEY)")
	flags.StringVar(&a.profile, "profile", "", "saved credential profile (env WAZZAPI_PROFILE)")
	flags.DurationVar(&a.timeout, "timeout", 60*time.Second, "HTTP request timeout")

	root.AddGroup(&cobra.Group{ID: "api", Title: "API commands:"}, &cobra.Group{ID: "cli", Title: "CLI commands:"})
	for _, cmd := range []*cobra.Command{a.authCommand(), a.commandsCommand(), a.describeCommand(), a.callCommand(), a.schemaCommand()} {
		cmd.GroupID = "cli"
		root.AddCommand(cmd)
	}
	groups := map[string]*cobra.Command{}
	for _, op := range a.doc.Operations {
		group, ok := groups[op.Group]
		if !ok {
			group = &cobra.Command{Use: op.Group, Short: "Manage " + strings.ReplaceAll(op.Group, "-", " "), GroupID: "api", Args: noArgs}
			groups[op.Group] = group
			root.AddCommand(group)
		}
		group.AddCommand(a.operationCommand(op))
	}
	return root
}

func noArgs(cmd *cobra.Command, args []string) error {
	if len(args) > 0 {
		return usageError{fmt.Errorf("unknown command %q for %q", args[0], cmd.CommandPath())}
	}
	return nil
}

// rewriteCall maps `wazzapi call <operationId> ...` to the generated command.
// Global flags may come before `call`.
func (a *app) rewriteCall(args []string) []string {
	valued := map[string]bool{"--base-url": true, "--api-key": true, "--profile": true, "--timeout": true}
	i := 0
	for i < len(args) && strings.HasPrefix(args[i], "-") {
		if valued[args[i]] {
			i++
		}
		i++
	}
	if i+1 >= len(args) || args[i] != "call" {
		return args
	}
	op, ok := a.doc.Find(args[i+1])
	if !ok {
		return args
	}
	return slices.Concat(args[:i], []string{op.Group, op.Name}, args[i+2:])
}

func (a *app) callCommand() *cobra.Command {
	return &cobra.Command{
		Use:   "call <operationId> [args...] [flags]",
		Short: "Run an API operation by its OpenAPI operationId",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			return usageError{fmt.Errorf("unknown operationId %q; run `wazzapi commands`", args[0])}
		},
	}
}

func (a *app) profileName() string {
	cfg, _ := auth.LoadConfig()
	return auth.ProfileName(a.profile, cfg)
}

// resolvedBaseURL applies --base-url > WAZZAPI_API_BASE_URL > profile > default.
func (a *app) resolvedBaseURL() string {
	cfg, _ := auth.LoadConfig()
	for _, candidate := range []string{a.baseURL, os.Getenv("WAZZAPI_API_BASE_URL"), cfg.Profiles[auth.ProfileName(a.profile, cfg)].BaseURL} {
		if strings.TrimSpace(candidate) != "" {
			return strings.TrimSpace(candidate)
		}
	}
	return DefaultBaseURL
}

func (a *app) resolver() auth.Resolver {
	return auth.Resolver{FlagAPIKey: a.apiKey, Profile: a.profileName(), OAuth: auth.OAuthClient{}}
}

// sdk builds the WazzAPI Go SDK client. A nil tokens sends no credential.
func (a *app) sdk(tokens wazzapi.TokenSource) (*wazzapi.Client, error) {
	opts := []wazzapi.Option{wazzapi.WithBaseURL(a.resolvedBaseURL()), wazzapi.WithTimeout(a.timeout), wazzapi.WithUserAgent("wazzapi-cli/" + Version)}
	if tokens != nil {
		opts = append(opts, wazzapi.WithTokenSource(tokens))
	}
	client, err := wazzapi.NewClient(opts...)
	if err != nil {
		return nil, usageError{err}
	}
	return client, nil
}

// tokenSource adapts the credential resolver to the SDK. Setting force
// makes the next Token call refresh a saved OAuth session.
type tokenSource struct {
	resolver auth.Resolver
	source   auth.Source
	force    bool
}

func (t *tokenSource) Token(ctx context.Context) (string, error) {
	token, source, err := t.resolver.Token(ctx, t.force)
	t.source, t.force = source, false
	if err != nil {
		return "", authError{err}
	}
	return token, nil
}

// send runs one request through the SDK. When the engine rejects a saved
// OAuth token with 401, it refreshes the session once and retries.
func (a *app) send(ctx context.Context, req *wazzapi.Request) (*wazzapi.Response, error) {
	tokens := &tokenSource{resolver: a.resolver()}
	client, err := a.sdk(tokens)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(ctx, req)
	if wazzapi.StatusCode(err) == 401 && tokens.resolver.CanRefresh(tokens.source) {
		tokens.force = true
		return client.Do(ctx, req)
	}
	return resp, err
}
