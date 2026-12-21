# WazzAPI CLI

`wazzapi` is the official command-line tool for [WazzAPI](https://wazzapi.com), the WhatsApp API for teams.

Send WhatsApp messages, link devices, read conversations, manage contacts, groups, templates, campaigns, webhooks, and Pull subscriptions — from your terminal, your scripts, or your CI jobs.

```bash
wazzapi auth login
wazzapi devices list
wazzapi messages send --whatsapp-account-id <device-id> --phone-number 6281234567890 --content "Hello from WazzAPI!"
```

## Highlights

- Every public WazzAPI endpoint is a command. Run `wazzapi commands` to see them all.
- Log in once in the browser, or use an API key.
- One profile for each workspace.
- JSON output that works with `jq`, and stable exit codes for scripts.
- `--dry-run` shows the exact request before you send it.
- Built on the [WazzAPI Go SDK](https://github.com/wazzapihq/wazzapi-go).

## Install

### Install script (macOS and Linux)

```bash
curl -fsSL https://raw.githubusercontent.com/wazzapihq/wazzapi-cli/main/install.sh | sh
```

The script downloads the latest release for your OS and CPU, verifies it against `checksums.txt`, and installs `wazzapi` to `/usr/local/bin`, or to `~/.local/bin` when `/usr/local/bin` is not writable.

| Variable | Purpose |
| --- | --- |
| `WAZZAPI_VERSION` | Install one release, for example `v0.1.0`. The default is the latest release. |
| `WAZZAPI_INSTALL_DIR` | Install to this directory. |

```bash
curl -fsSL https://raw.githubusercontent.com/wazzapihq/wazzapi-cli/main/install.sh | WAZZAPI_VERSION=v0.1.0 WAZZAPI_INSTALL_DIR="$HOME/bin" sh
```

To read the script before you run it, download it first: `curl -fsSLO https://raw.githubusercontent.com/wazzapihq/wazzapi-cli/main/install.sh`.

### Download a release with curl

Each [release](https://github.com/wazzapihq/wazzapi-cli/releases) has archives for Linux, macOS, and Windows on `amd64` and `arm64`, plus `checksums.txt`. The archive name is `wazzapi_<version>_<os>_<arch>.tar.gz` (`.zip` on Windows).

```bash
VERSION=0.1.0
OS=linux      # linux or darwin
ARCH=amd64    # amd64 or arm64

curl -fsSLO "https://github.com/wazzapihq/wazzapi-cli/releases/download/v${VERSION}/wazzapi_${VERSION}_${OS}_${ARCH}.tar.gz"
curl -fsSLO "https://github.com/wazzapihq/wazzapi-cli/releases/download/v${VERSION}/checksums.txt"
grep " wazzapi_${VERSION}_${OS}_${ARCH}.tar.gz\$" checksums.txt | sha256sum -c -   # macOS: shasum -a 256 -c -
tar -xzf "wazzapi_${VERSION}_${OS}_${ARCH}.tar.gz" wazzapi
sudo install -m 0755 wazzapi /usr/local/bin/wazzapi
```

On Windows (PowerShell):

```powershell
$Version = "0.1.0"
curl.exe -fsSLO "https://github.com/wazzapihq/wazzapi-cli/releases/download/v$Version/wazzapi_${Version}_windows_amd64.zip"
Expand-Archive "wazzapi_${Version}_windows_amd64.zip" -DestinationPath "$env:LOCALAPPDATA\wazzapi"
# Add $env:LOCALAPPDATA\wazzapi to your PATH
```

### Go

With Go 1.24 or later:

```bash
go install github.com/wazzapihq/wazzapi-cli/cmd/wazzapi@latest
```

Make sure `$(go env GOPATH)/bin` is on your `PATH`.

### Check the install

```bash
wazzapi --version
```

Shell completion is available for bash, zsh, fish, and PowerShell. For example:

```bash
wazzapi completion zsh > "${fpath[1]}/_wazzapi"
```

## Get started

### 1. Log in

```bash
wazzapi auth login
```

The CLI opens the WazzAPI consent page in your browser. Sign in, pick a workspace, and approve the permissions. The CLI saves the session and refreshes it for you.

Add `--no-open` to print the login URL instead of opening a browser. The browser must reach `http://127.0.0.1` on the machine that runs the CLI.

On a remote server or over SSH, log in with a device code:

```sh
wazzapi auth login --device
```

The CLI prints a URL and a code such as `ABCD-EFGH`. Open the URL on any device, confirm that the code matches, then choose a workspace. The CLI saves the token when you approve. The CLI selects the device code automatically in an SSH session or on Linux without a display. Pass `--device=false` to force the browser login. Never enter a code that someone else sent you.

### 2. Or use an API key

Create an API key in the dashboard under **Developers → Credentials**. Then use it for one shell:

```bash
export WAZZAPI_API_KEY=YOUR_API_KEY
```

Or save it in your profile:

```bash
echo "$WAZZAPI_API_KEY" | wazzapi auth login --with-token
```

> **Warning:** Treat API keys and tokens like passwords. Do not commit them, and prefer `WAZZAPI_API_KEY` over the `--api-key` flag on shared machines, because other users can see command-line flags.

### 3. Send your first message

Find the ID of a connected device:

```bash
wazzapi devices list --status connected
```

Send a message from it:

```bash
wazzapi messages send \
  --whatsapp-account-id c053d8ef-6c19-4ecb-9cc5-a4a64be79d92 \
  --phone-number 6281234567890 \
  --content "Hi {{firstName}}, your order is ready." \
  -F custom_variables.firstName=Rani
```

## Commands

Commands have the form `wazzapi <group> <command>`:

| Group | Examples |
| --- | --- |
| `devices` | `list`, `get`, `link`, `get-qr`, `pair-phone`, `get-status`, `disconnect`, `reconnect` |
| `messages` | `send`, `send-image`, `send-document`, `send-location`, `list`, `get`, `retry`, `cancel-scheduled` |
| `interactive` | `send-button-message`, `send-list-message` |
| `conversations` | `list`, `get`, `list-messages`, `search-messages`, `reply-to`, `start`, `react-message` |
| `contacts` | `list`, `create`, `update`, `delete`, `list-groups`, `add-to-group`, `import-from-csv`, `export-to-csv` |
| `groups` | `list`, `create`, `get-participants`, `add-participant`, `send-text`, `set-name`, `get-invite-link` |
| `templates` | `list`, `create`, `preview`, `get-builtin-variables` |
| `campaigns` | `list`, `create`, `execute`, `pause`, `resume`, `list-recipients` |
| `webhooks` | `list`, `create`, `ping`, `list-events` |
| `pull` | `create-subscription`, `poll-events`, `rotate-token`, `skip-event` |
| `media` | `create-upload` |
| More | `labels`, `quick-replies`, `chat-groups`, `agents`, `personas`, `llm-profiles`, `inbox`, `link-preview` |

Discover commands and their inputs:

```bash
wazzapi commands                 # every command
wazzapi commands messages        # one group
wazzapi messages send --help     # flags for one command
wazzapi describe messages send   # full request schema as JSON
```

### Arguments and flags

- IDs in the URL are positional arguments: `wazzapi devices get-qr <device_id>`.
- Filters and options are flags: `wazzapi messages list --status failed --limit 20`.
- Top-level body fields are flags too: `--phone-number`, `--content`.
- Boolean flags turn on with `--flag`. Turn one off with `--flag=false`.

### Request bodies

| Input | Effect |
| --- | --- |
| `--data '<json>'` | Set the whole JSON body. `--data @file.json` reads a file. `--data -` reads stdin. |
| `-F key=value` | Set a typed field. `true`, `5`, `null`, and `[1,2]` keep their JSON type. `@file` reads a file as text. |
| `-f key=value` | Set a text field. Use it for values such as phone numbers that look like numbers. |
| `--<field>` | Set a top-level field, with a type check. |

Dotted keys nest: `-F custom_variables.name=Budi` sends `{"custom_variables":{"name":"Budi"}}`. Later inputs win: `--data`, then `-F`/`-f`, then field flags.

Upload a file with a file flag:

```bash
wazzapi media create-upload --file ./menu.jpg
```

### Preview a request

`--dry-run` prints the method, URL, headers, and body, and sends nothing. The output hides your token:

```bash
wazzapi messages send --phone-number 6281234567890 --whatsapp-account-id <id> --content hi --dry-run
```

## Output

- In a terminal, the CLI prints indented JSON. In a pipe, it prints compact JSON, so `jq` works without flags:

  ```bash
  wazzapi devices list | jq -r '.devices[] | "\(.id) \(.status) \(.name)"'
  ```

- `--out FILE` saves the raw response, for example an image or an export.
- Errors go to stderr. In a pipe, an error is one JSON object with `error`, `status`, `body`, and `exit_code`.

### Exit codes

| Code | Meaning |
| --- | --- |
| 0 | Success |
| 1 | Network, server, or other error |
| 2 | Usage error, for example a missing argument or field |
| 3 | Not logged in, or the credential was rejected (401) |
| 4 | Permission denied (403) |
| 5 | Not found (404) |
| 6 | Validation error (400 or 422) |
| 7 | Conflict (409), for example a device that is not connected |
| 8 | Rate limited (429) |

The CLI never retries a write. If a send times out, check the message list before you send again.

## Profiles and workspaces

A login belongs to one workspace. Use a profile for each workspace:

```bash
wazzapi auth login --profile acme
wazzapi --profile acme devices list
wazzapi auth use acme            # make acme the default
```

| Command | Purpose |
| --- | --- |
| `wazzapi auth status` | Show the profile, credential, workspace, scopes, and token expiry. |
| `wazzapi auth token` | Print the current token for another tool, for example `curl`. Keep it secret. |
| `wazzapi auth logout` | Revoke the session and remove the saved credential. |

The CLI uses the first credential that it finds: `--api-key`, then `WAZZAPI_API_KEY`, then the saved profile.

The CLI stores credentials with file mode `0600` in your user config directory (`~/.config/wazzapi` on Linux, `~/Library/Application Support/wazzapi` on macOS, `%AppData%\wazzapi` on Windows). To revoke a browser login from the dashboard, open **Settings → Connected apps**.

## Use in scripts and CI

Set an API key as a secret, then call the CLI:

```bash
export WAZZAPI_API_KEY="$WAZZAPI_API_KEY_SECRET"
wazzapi messages send --whatsapp-account-id "$DEVICE_ID" --phone-number "$ONCALL_PHONE" \
  --content "Deploy $GIT_SHA finished" || exit $?
```

Branch on the exit code, not on the error text.

## Stay current

The CLI builds its commands from the public WazzAPI API schema. When WazzAPI adds endpoints, download the new schema. You do not need to reinstall:

```bash
wazzapi schema refresh
```

`wazzapi schema status` shows the active schema. `wazzapi schema reset` returns to the built-in schema.

## Configuration

| Variable or flag | Default | Purpose |
| --- | --- | --- |
| `--api-key`, `WAZZAPI_API_KEY` | none | API key for the command. |
| `--profile`, `WAZZAPI_PROFILE` | `default` | Saved profile. |
| `--base-url`, `WAZZAPI_API_BASE_URL` | `https://api.wazzapi.com` | API host. |
| `--timeout` | `60s` | Request timeout. |
| `WAZZAPI_OAUTH_ISSUER_URL` | `https://auth.wazzapi.com` | Login server. |
| `WAZZAPI_CONFIG_DIR` | user config directory | Credential directory. |
| `WAZZAPI_CACHE_DIR` | user cache directory | Schema cache directory. |

## Related

- Go SDK: <https://github.com/wazzapihq/wazzapi-go>
- Python SDK: <https://github.com/wazzapihq/wazzapi-py>
- Node.js SDK: <https://github.com/wazzapihq/wazzapi-node>
- AI assistants: connect the WazzAPI MCP server at `https://mcp.wazzapi.com/mcp`.

## Contributing

See [CONTRIBUTING.md](CONTRIBUTING.md).

## License

MIT. See [LICENSE](LICENSE).
