# tau

`tau` is a terminal assistant for quick questions and small edits, built for
DeepSeek. Start it, ask something, and it works for a moment — thinks, runs a
command, reads a file, looks something up — then answers, in a full-screen view
you leave with `ctrl+c` or `/exit`.

## Install

```sh
go install github.com/xrzks/tau@latest
```

Requires Go 1.27 or newer and macOS, whose Seatbelt sandbox tau uses to confine
itself. Set `DEEPSEEK_API_KEY` to your DeepSeek API key.

## Usage

```text
tau [sandbox options] [options] [question...]
```

tau can read and write the directory you start it in (except `.env*` and git
config and hooks, so it can commit) and, after each turn, lets you keep or
revert each file it changed with `/changes`. With piped input or output it
answers once and exits.

## Options

| Flag                         | Alias | Description                                                                        |
| ---------------------------- | ----- | ---------------------------------------------------------------------------------- |
| `--continue`                 | `-c`  | continue the newest session in this directory                                      |
| `--resume`                   |       | pick a session in this directory to continue                                       |
| `--reasoning-effort <level>` | `-e`  | thinking level: `low`, `high` or `max` (default: `low`, or `TAU_REASONING_EFFORT`) |
| `--read-only`                | `-ro` | answer only: the launch directory stays read-only (implied by `--no-cwd`)          |
| `--no-tools`                 |       | answer from the question alone, with no tools; implies `-ro`                       |
| `--web`                      |       | answer from the web, with only the `search` and `fetch` tools; implies `-ro`       |
| `--math`                     |       | write the LaTeX in a piped answer as Unicode, for programs that render Markdown    |
| `--draft <text>`             | `-d`  | open the prompt with `<text>` in it, unsent, to edit before sending                |
| `--model <name>`             |       | DeepSeek model (default: `deepseek-flash`, or `TAU_MODEL`)                         |
| `--base-url <url>`           |       | DeepSeek API base URL (default: `https://api.deepseek.com`, or `TAU_BASE_URL`)     |
| `--help`                     | `-h`  | show help                                                                          |
| `--version`                  | `-v`  | print the version                                                                  |

Sandbox options come before any other option:

| Flag           | Description                                                  |
| -------------- | ------------------------------------------------------------ |
| `--no-cwd`     | hide the launch directory's contents from tau; implies `-ro` |
| `--no-sandbox` | run unconfined, and say so                                   |
| `--dry-run`    | print the planned `sandbox-exec` command without running it  |

## Examples

```sh
# open a prompt; ask, read the answer, ask a follow-up
tau

# send the question first, then stay open for follow-ups
tau how do I list open ports

# attach stdin; the answer goes to stdout
cat err.log | tau why does this fail

# make the edits, then keep or revert each file with /changes
tau rename getUser to fetchUser

# continue the newest session from this directory
tau -c

# answer only, and think harder
tau -ro -e high
```

## Documentation

- [Usage](docs/usage.md): steering, piped use, keys and commands, exit status
- [Edits](docs/edits.md): reviewing changes, scratch directory
- [Configuration](docs/configuration.md): environment and behaviour limits
- [Commands and skills](docs/commands.md): your own from `~/.agents`
- [Sandbox](docs/sandbox.md): paths, environment, tests
- [Sessions](docs/sessions.md): sessions and transcript records

## Development

```sh
just check    # golangci-lint (with gofmt and go vet), go test -race
just build    # bin/tau, stamped with git describe
just fuzz     # fuzz the parsers of untrusted input
```

The sandbox tests apply the Seatbelt profile for real, so the suite needs macOS.

## License

MIT. See [LICENSE](LICENSE).
