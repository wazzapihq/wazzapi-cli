package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"os"
	"unicode/utf8"

	"github.com/wazzapihq/wazzapi-go"
)

// Exit codes. Scripts and agents branch on these instead of parsing text.
const (
	ExitOK         = 0
	ExitError      = 1
	ExitUsage      = 2
	ExitAuth       = 3
	ExitForbidden  = 4
	ExitNotFound   = 5
	ExitValidation = 6
	ExitConflict   = 7
	ExitRateLimit  = 8
)

type usageError struct{ error }

func (e usageError) Unwrap() error { return e.error }

type authError struct{ error }

func (e authError) Unwrap() error { return e.error }

func statusExit(status int) int {
	switch status {
	case 401:
		return ExitAuth
	case 403:
		return ExitForbidden
	case 404:
		return ExitNotFound
	case 400, 422:
		return ExitValidation
	case 409:
		return ExitConflict
	case 429:
		return ExitRateLimit
	}
	return ExitError
}

// report writes the error to stderr. A terminal gets readable text. A pipe
// gets one JSON object so agents can parse the API error body.
func (a *app) report(err error) int {
	var apiErr *wazzapi.APIError
	var usage usageError
	var authErr authError
	code := ExitError
	switch {
	case errors.As(err, &apiErr):
		code = statusExit(apiErr.StatusCode)
	case errors.As(err, &usage):
		code = ExitUsage
	case errors.As(err, &authErr):
		code = ExitAuth
	}

	if a.io.ErrTTY {
		fmt.Fprintln(a.io.Err, "error:", firstLine(err, apiErr))
		if apiErr != nil && len(bytes.TrimSpace(apiErr.Body)) > 0 {
			fmt.Fprintln(a.io.Err, string(prettyJSON(apiErr.Body)))
		}
		if code == ExitAuth {
			fmt.Fprintln(a.io.Err, "hint: run `wazzapi auth login`, or set WAZZAPI_API_KEY")
		}
		return code
	}
	payload := map[string]any{"error": firstLine(err, apiErr), "exit_code": code}
	if apiErr != nil {
		payload["status"] = apiErr.StatusCode
		var body any
		if json.Unmarshal(apiErr.Body, &body) == nil {
			payload["body"] = body
		} else if len(apiErr.Body) > 0 {
			payload["body"] = string(apiErr.Body)
		}
	}
	encoded, _ := json.Marshal(payload)
	fmt.Fprintln(a.io.Err, string(encoded))
	return code
}

func firstLine(err error, apiErr *wazzapi.APIError) string {
	if apiErr != nil {
		return "wazzapi api returned " + apiErr.Status
	}
	return err.Error()
}

func prettyJSON(raw []byte) []byte {
	var out bytes.Buffer
	if json.Indent(&out, bytes.TrimSpace(raw), "", "  ") != nil {
		return raw
	}
	return out.Bytes()
}

func isJSON(contentType string, body []byte) bool {
	media, _, _ := mime.ParseMediaType(contentType)
	if media == "application/json" || (len(media) > 5 && media[len(media)-5:] == "+json") {
		return true
	}
	return media == "" && json.Valid(body)
}

// writeValue prints JSON: indented on a terminal, compact on a pipe.
func (a *app) writeValue(value any) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return a.writeJSON(raw)
}

func (a *app) writeJSON(raw []byte) error {
	var out bytes.Buffer
	var err error
	if a.io.OutTTY {
		err = json.Indent(&out, bytes.TrimSpace(raw), "", "  ")
	} else {
		err = json.Compact(&out, raw)
	}
	if err != nil {
		out.Reset()
		out.Write(raw)
	}
	out.WriteByte('\n')
	_, err = a.io.Out.Write(out.Bytes())
	return err
}

// writeResponse prints an API response. --out saves the raw body. Binary
// bodies need --out or a pipe so they never fill a terminal.
func (a *app) writeResponse(resp *wazzapi.Response, outPath string) error {
	if outPath != "" {
		if err := os.WriteFile(outPath, resp.Body, 0o600); err != nil {
			return err
		}
		fmt.Fprintf(a.io.Err, "saved %d bytes (%s) to %s\n", len(resp.Body), resp.ContentType(), outPath)
		return nil
	}
	if len(bytes.TrimSpace(resp.Body)) == 0 {
		return nil
	}
	if isJSON(resp.ContentType(), resp.Body) {
		return a.writeJSON(resp.Body)
	}
	if a.io.OutTTY && !utf8.Valid(resp.Body) {
		return usageError{fmt.Errorf("response is binary (%s, %d bytes); save it with --out FILE", resp.ContentType(), len(resp.Body))}
	}
	_, err := a.io.Out.Write(resp.Body)
	return err
}
