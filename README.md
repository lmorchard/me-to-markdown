# me-to-markdown

A unified CLI tool for fetching, caching, and exporting personal data exhaust from multiple sources (Mastodon, Linkding, GitHub, Spotify, YouTube, and Pocket Casts).

Designed for periodic personal-data summaries — weeknotes, journals, "what did I do this week" reports, and local LLM ingestion pipelines.

## Architecture

In late 2026, `me-to-markdown` was rewritten from an orchestrator of separate subprocess CLIs into a **single, self-contained Go binary with a local SQLite exhaust cache**:

```
               ┌────────────────────────────────────────────────────────┐
               │                        Sources                         │
               │  [mastodon]  [linkding]  [github]  [spotify]  [youtube]│
               │                      [pocketcasts]                     │
               └───────────────────────────┬────────────────────────────┘
                                           │
                                  sync (parallel API)
                                           ▼
                               ┌───────────────────────┐
                               │  Local SQLite Cache   │
                               │     (exhaust.db)      │
                               │  - items + raw JSON   │
                               │  - sync cursors       │
                               │  - OAuth tokens       │
                               └───────────┬───────────┘
                                           │
                                  export (0ms network)
                                           ▼
                     ┌─────────────────────┼─────────────────────┐
                     ▼                     ▼                     ▼
            [Markdown Formatter]     [Structured JSON]     [JSON Lines]
             (Weeknotes drafts)      (Agent Pipelines)     (Unix pipes)
```

### Key Benefits

1. **Single Binary**: All 6 sources are built directly into Go packages (`internal/sources/`). No package manager, no release asset downloading. Sync and export run fully in-process; the three interactive auth flows for Spotify, YouTube, and Pocket Casts are the one exception — see [Interactive auth](#interactive-auth).
2. **Decoupled Fetching & Output**:
   - `me-to-markdown sync` hits the APIs and incrementally updates the local SQLite cache.
   - `me-to-markdown export` queries the local SQLite cache in milliseconds. You can run export dozens of times while iterating on templates, prompts, or post drafts with zero network calls.
3. **Structured & Raw Output**:
   - `--format markdown` (default): Pre-formatted Jekyll/Hugo weeknotes sections.
   - `--format json`: Clean structured JSON list with normalized fields (`tags`, `media[]`, `url`, `title`, `summary`).
   - `--format jsonl`: Line-delimited JSON for unix pipes, `jq`, or LLM map-reduce tasks.
   - Preserves original `raw_payload` JSON for every item, so new fields or metadata can always be extracted later without re-fetching.

## Install

Requires Go 1.25+.

```sh
git clone https://github.com/lmorchard/me-to-markdown.git
cd me-to-markdown
make build
```

Binary lands at `./me-to-markdown` in the repository root. Copy it to `~/.local/bin/` or anywhere on your `$PATH`.

### Dev iteration on a sibling tool

Auth is the only path that shells out, so it is the only command affected by this gotcha. If you are editing `spotify-to-markdown`, `youtube-to-markdown`, or `pocketcasts-to-markdown`:

1. Run `make build` in that repository.
2. Make sure the fresh binary is the one `me-to-markdown` resolves: run it from a directory on `$PATH`, or copy it over the managed copy.
3. Then run `me-to-markdown auth --tool <slug>`.

Resolution order is `$PATH` first, then `$XDG_DATA_HOME/me-to-markdown/bin`. A stale copy in the managed directory wins whenever the fresh build is not on `$PATH`. That is the confusing case: `./youtube-to-markdown auth` uses your edit while `me-to-markdown auth --tool youtube` still runs the previous build. If the two disagree, compare the resolved path and hash:

```sh
command -v youtube-to-markdown                                    # first lookup
ls -l "${XDG_DATA_HOME:-$HOME/.local/share}/me-to-markdown/bin/youtube-to-markdown"  # second lookup
```

## Quick Start

```sh
# 1. Check source authentication status
me-to-markdown list

# 2. Sync recent activity into the local cache (e.g. last 7 days)
me-to-markdown sync --since 7d

# 3. Inspect cached data volume
me-to-markdown status

# 4. Export Markdown for weeknotes
me-to-markdown export --since 7d -o weeknotes.md

# 5. Or export structured JSON for local models and agents
me-to-markdown export --since 7d --format json -o weeknotes.json
```

## Commands

| Command | What it does |
|---|---|
| `sync` | Fetch recent data from upstream APIs and update local SQLite cache. |
| `export` | Query local SQLite cache and output Markdown, JSON, or JSONL. |
| `opml` | Export Pocket Casts podcast subscriptions (with folders or `--flat`) as OPML 2.0. |
| `status` | Display item counts, time ranges, and sync health per source. |
| `list` | Show registered sources and their authentication status. |
| `auth` | Walk interactive credential setup for any missing/expired sources. |
| `init` | Scaffold `me-to-markdown.yaml` and sample `~/.config/me-to-markdown/env`. |
| `version`| Print version information. |

### `sync` Flags

| Flag | Description | Default |
|---|---|---|
| `--since` | Backfill time window (`YYYY-MM-DD`, `7d`, `168h`) | last synced cursor |
| `--include` | Comma-separated source slugs to sync | all sources |
| `--exclude` | Comma-separated source slugs to skip | none |
| `--full-reindex` | Ignore cached sync cursors and re-query full window | false |

### `export` Flags

| Flag | Description | Default |
|---|---|---|
| `--since` | Start of time window (`YYYY-MM-DD`, `7d`, `168h`) | required |
| `--until` | End of time window (`YYYY-MM-DD`, end-of-day inclusive) | now |
| `-o`, `--output` | Combined output file | stdout |
| `-d`, `--output-dir` | Write one `{slug}.md` (or `{slug}.json`) file per source into this directory | unset |
| `--format` | Output format: `markdown`, `json`, `jsonl` | `markdown` |
| `--sync` | Trigger an automatic sync before querying | false |
| `--include` | Comma-separated source slugs to export | all sources |
| `--exclude` | Comma-separated source slugs to skip | none |

### `opml` Flags

Exports your current Pocket Casts subscriptions and folders as an OPML 2.0 feed list (using Pocket Casts' unofficial endpoints: `/user/podcast/list`, `refresh.pocketcasts.com/import/export_feed_urls`, and `cache.pocketcasts.com/mobile/podcast/full/{uuid}`).

| Flag | Description | Default |
|---|---|---|
| `-o`, `--output` | Output file | stdout |
| `--flat` | Flatten folder hierarchy into a single alphabetical list | false |
| `--title` | OPML document `<title>` | `Pocket Casts Subscriptions` |

Source slugs: `mastodon`, `linkding`, `github`, `spotify`, `youtube`, `pocketcasts`.

## Interactive auth

`me-to-markdown auth` walks credential setup and, for three of the six sources, launches the browser login that the sibling tool owns. Those three cannot authenticate without it:

| Source | Binary it runs |
|---|---|
| `spotify` | `spotify-to-markdown auth` |
| `youtube` | `youtube-to-markdown auth` |
| `pocketcasts` | `pocketcasts-to-markdown login --email … --password-stdin` |

Mastodon, Linkding, and GitHub need only a token in the env file, and every command other than `auth` runs in-process.

Resolution order is `$PATH` first, then `$XDG_DATA_HOME/me-to-markdown/bin` (default `~/.local/share/me-to-markdown/bin`). When neither location has the binary, the command fails with an error that names the binary and both places it looked.

## Credentials & Environment

`me-to-markdown` loads credentials from `$XDG_CONFIG_HOME/me-to-markdown/env` (default `~/.config/me-to-markdown/env`) or ambient environment variables:

```text
MASTODON_SERVER=https://mastodon.social
MASTODON_ACCESS_TOKEN=...
LINKDING_URL=https://bookmarks.example.com
LINKDING_TOKEN=...
GITHUB_TOKEN=ghp_...
SPOTIFY_CLIENT_ID=...
YOUTUBE_CLIENT_ID=...
YOUTUBE_CLIENT_SECRET=...
POCKETCASTS_EMAIL=you@example.com
POCKETCASTS_PASSWORD=...
```

OAuth tokens for Spotify and YouTube are automatically persisted and refreshed in the local SQLite database (`~/.local/share/me-to-markdown/exhaust.db`). Existing tokens from legacy `state.db` files are automatically discovered on first run.

## License

MIT — see `LICENSE`.
