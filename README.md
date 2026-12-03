# jira8

CLI tool for interacting with Jira Server 8 REST API v2. It ships with an agent
skill so coding agents (Claude Code and others) can drive it from the shell.

## Quick Setup

Requires [Go](https://go.dev/) and [Task](https://taskfile.dev/).

```bash
task setup
```

This will:

1. Build the binary
2. Install it to `$PREFIX/bin`: `~/.local/bin` by default (`~/bin` on Windows).
   Override with `PREFIX=/opt/tools task setup`
3. Create `~/.jira.yaml` from the example template

Then edit `~/.jira.yaml` with your credentials and verify:

```bash
task verify
```

### Available tasks

| Task | Description |
|------|-------------|
| `task setup` | Full setup: build + install + create config |
| `task build` | Build the binary |
| `task install` | Build (with version info) and copy to `$PREFIX/bin` |
| `task setup-config` | Copy config template to `~/.jira.yaml` |
| `task verify` | Check binary and config are OK |
| `task lint` | Run gofmt + go vet |
| `task test` | Run all tests |
| `task clean` | Remove built binary |

### Manual installation

```bash
go build -o jira8 .
cp jira8 ~/bin/       # or ~/.local/bin/ on Linux
```

## Configuration

Create `~/.jira.yaml`:

```yaml
# Basic Auth (user + password)
url: https://jira.example.com/jira
user: your.username
password: your.password
project: MYPROJ
```

Or with a Personal Access Token (if enabled on your Jira instance):

```yaml
url: https://jira.example.com/jira
token: <your-personal-access-token>
project: MYPROJ
```

`url` and the credentials are required. `project` is optional: without it,
commands that need a project ask for `--project`, and `issue list` searches
every project you can see.

### Configuration priority (highest to lowest)

1. CLI flags (`--url`, `--token`, `--project`; `--config` picks another file)
2. Environment variables
3. `~/.jira.yaml`

### Environment variables

| Variable | Description |
|----------|-------------|
| `JIRA_URL` | Jira server URL |
| `JIRA_USER` | Username for Basic Auth |
| `JIRA_PASSWORD` | Password for Basic Auth |
| `JIRA_TOKEN` | Personal Access Token (Bearer auth) |
| `JIRA_PROJECT` | Default project key |

You can override the default project per-command or per-session:

```bash
jira8 issue list --project OTHER                  # per-command
JIRA_PROJECT=OTHER jira8 issue list               # per-command via env
export JIRA_PROJECT=OTHER && jira8 issue list     # per-session
```

To see what is actually in play, and whether it works:

```bash
jira8 config show     # file read, each value and where it came from, problems (secrets redacted)
jira8 ping            # Jira version, base URL and latency (no login needed)
jira8 user me         # the authenticated user: checks the credentials
```

## Usage

### List issues

```bash
jira8 issue list                              # all issues in default project
jira8 issue list --status "In Progress"       # filter by status
jira8 issue list --assignee me                # assigned to current user
jira8 issue list --type Story                 # filter by issue type
jira8 issue list --epic MYPROJ-42             # issues linked to this Epic
jira8 issue list --jql "project = MYPROJ AND priority = High"
jira8 issue list --label backend --label urgent   # all of these labels
jira8 issue list --reporter me --priority Major --component API
jira8 issue list --text "timeout"             # summary, description, comments
jira8 issue list --updated-after -7d          # or --created-after 2026-10-01
jira8 issue list --sort created --asc         # created, updated, priority, key, rank
jira8 issue list --max 100                    # up to 100 results (default 50)
jira8 issue list --all                        # every match
jira8 issue list --fields labels,components -o json   # extra fields by id
```

Filters combine with AND; `--jql` replaces them. When more issues match than
are shown, a note on stderr says how many.

### View issue

```bash
jira8 issue view MYPROJ-123
jira8 issue view MYPROJ-123 -o json
jira8 issue view MYPROJ-123 --with-history       # + History: who changed which field, when
```

The text view shows the fields, description, links, attachments, the worklog
total with its latest entries, the last comments and, with `--with-history`,
the history. `-o json` carries all of it in full.

History values longer than 200 characters or spanning several lines (typically
description edits, which store the whole text every time) are trimmed to their
first line plus `… (N chars)`. With `-o json` they come back in full.

### Create issue

```bash
jira8 issue create --summary "Fix login bug" --type Bug
jira8 issue create --summary "New feature" --type Story --description "Details..." --assignee me --priority High
jira8 issue create --summary "Ingest worker" --type Story --epic-link MYPROJ-42   # link to Epic
jira8 issue create --summary "Q2 Refactor" --type Epic --epic-name "Q2 Refactor"  # Epic
jira8 issue create --summary "Write tests" --type Sub-task --parent MYPROJ-123    # Sub-task
```

Long descriptions and bodies can come from a file or stdin, and from Markdown;
see [Markdown and Wiki Markup](#markdown-and-wiki-markup).

### Edit issue

```bash
jira8 issue edit MYPROJ-123 --summary "Updated title"
jira8 issue edit MYPROJ-123 --assignee john.doe --priority Medium
jira8 issue edit MYPROJ-123 --assignee ""              # unassign
jira8 issue assign MYPROJ-123 jdoe                     # assign only (needs just the Assign permission)
jira8 issue watch MYPROJ-123                           # watch / unwatch it (you, or a user as 2nd arg)
jira8 issue watchers MYPROJ-123
jira8 issue reindex MYPROJ-123 MYPROJ-124 -o json      # after a direct DB fix: JQL sees it again (admin)
jira8 issue import issues.json --markdown --dry-run     # create issues with their original dates (admin; Jira's JSON importer format)
jira8 issue edit MYPROJ-123 --epic-link MYPROJ-42      # link to Epic
jira8 issue edit MYPROJ-123 --epic-link ""             # detach from Epic
jira8 issue edit MYPROJ-123 --due-date 2026-09-24 --original-estimate 5d
jira8 issue edit MYPROJ-123 --due-date ""              # clear the due date
```

### Delete issues

```bash
jira8 issue delete MYPROJ-123 --dry-run                 # show what would be deleted
jira8 issue delete MYPROJ-123 MYPROJ-124                # asks once; --yes in scripts
jira8 issue delete MYPROJ-123 --subtasks --yes -o json  # with its sub-tasks: Jira refuses a parent otherwise
```

Deleting cannot be undone and needs the Delete Issues permission. Jira sends its
"Issue Deleted" notification as the project's scheme says; the REST API has no
switch to silence it.

`--due-date` sets Jira's `duedate` field (`YYYY-MM-DD`). `--original-estimate`
sets `timetracking.originalEstimate`, in Jira's own shorthand (`3d`, `5h`,
`30m`) — this is the up-front estimate, not time already spent; log actual
hours worked with `issue worklog-add` instead.

### Labels, components, versions and custom fields

```bash
jira8 issue create --summary "Export" --type Story --labels backend,api --field "Story Points=5"
jira8 issue edit MYPROJ-123 --add-label urgent --remove-label triage
jira8 issue edit MYPROJ-123 --labels ""                                # clear labels
jira8 issue edit MYPROJ-123 --field "Component/s=core,ui" --field "Fix Version/s=2.4"
jira8 issue edit MYPROJ-123 --field customfield_10300='{"value":"Gold"}'   # raw JSON
```

`--field NAME=VALUE` accepts a field name or id from `project fields` (create
screen) or `issue fields KEY` (edit screen). The value is converted by field
type (numbers, options, users, versions, components; arrays by commas or
repeated flags), `""` clears it, and `{…}`/`[…]` is sent as raw JSON. Fields
are checked against the screen before anything is written, so a field the
project does not show, or a value outside its options, fails with the valid
choices. `epic create|edit` take the same flags.

### Epics

Dedicated ergonomic subcommand for Epic CRUD and child listing. Custom field IDs
(`Epic Name`, `Epic Link`) are resolved dynamically from the Jira instance on
first use — no hardcoded `customfield_XXXXX` required.

```bash
jira8 epic list                                   # Epics in default project
jira8 epic list --status "In Progress"
jira8 epic list --progress --max 0                # children todo/doing/done + estimates per Epic

jira8 epic view MYPROJ-42                         # Epic + its children
jira8 epic view MYPROJ-42 --no-children           # Epic only
jira8 epic children MYPROJ-42                     # just the children table

jira8 epic create --name "Q2 Refactor" --summary "Refactor billing pipeline"
jira8 epic create --name "Q2 Refactor" --summary "..." --description "..." --priority High

jira8 epic edit MYPROJ-42 --name "Q2 Refactor (rev 2)"
jira8 epic edit MYPROJ-42 --summary "New summary" --assignee me
```

### Transitions

```bash
jira8 issue transitions MYPROJ-123               # list available transitions
jira8 issue transition MYPROJ-123 --to "Done"    # perform transition
jira8 issue transition MYPROJ-123 --to "Done" --field "Resolution=Won't Fix" --comment "Duplicate of MYPROJ-99"
```

`issue transitions` shows the fields each transition's screen asks for. Pass
them with `--field` (same rules as `issue edit --field`); a required one left
out fails before anything is sent. `--comment` (or `--comment-file`, with
`--markdown`) is added right after the transition: Jira silently drops a
comment sent inside a transition that has no screen, so jira8 never does that.

### Kanban boards

```bash
jira8 board list --project MYPROJ                       # id, type, name
jira8 board view "Team Kanban" --project MYPROJ         # columns, issues in board order, WIP
jira8 board view 110 --column "In Progress" --max 50    # one column
jira8 board view 110 --assignee me --max 0              # your counts per column
jira8 board view 110 --stale 7d                         # flag cards stuck for a week
jira8 board view 110 --by-assignee --stale 7d           # work in progress per person
jira8 board flow 110 --since 30d                        # throughput, cycle time p50/p85, time per column
jira8 board aging 110 --older-than 14d                  # age of every in-progress card
jira8 issue move MYPROJ-1 --column "In Progress" --top  # drag a card: transition + rank
```

`issue move` finds the transition that leads into the column, runs it (with
`--field` and `--comment` as in `issue transition`) and optionally ranks the
card at the top or bottom. `--stale` checks only in-progress columns.
`--by-assignee` counts the cards of those columns per person.

`board flow` measures the issues that reached the last column in the period:
throughput per week, cycle time (calendar days from the first in-progress
column, or `--start-column`, to done) as p50/p85/max, and how that time splits
across the columns. It reads each issue's history, without the board's kanban
sub-filter so older done issues count.

`board aging` gives every in-progress card two ages: days in its current
column, and days since its work started (same rule as `board flow`). A card
older than the cycle time p85 is already slower than 85% of the finished ones.

`board view` reads the board as Jira draws it: its saved filter and kanban
sub-filter (old Done issues stay hidden), its columns and their statuses, and
the rank order. Each column shows its count and WIP limits, and is flagged
`OVER MAX` / `OVER MIN` when the count (without sub-tasks, if the board says
so) breaks them. `--max` limits the issues listed per column (default 10).

### Ranking (kanban order)

Ranking changes the **vertical** position of an issue inside a board column. It
never changes the status — moving an issue to another column is a transition.

```bash
jira8 issue rank MYPROJ-123 --top                       # first position of its column
jira8 issue rank MYPROJ-123 --bottom                    # last position of its column
jira8 issue rank MYPROJ-123 --before MYPROJ-99          # immediately above another issue
jira8 issue rank MYPROJ-123 --after MYPROJ-99           # immediately below another issue
jira8 issue rank MYPROJ-1 MYPROJ-2 --top --board 110    # a block, keeping relative order
```

`--top` / `--bottom` work out which column the issue currently sits in (from the
board's status mapping) and move it to that column's edge. When the project has
more than one board, pass `--board` with an ID or name; without it the error lists
the candidates:

```
Error: project MYPROJ has 5 boards, specify one: "Team Kanban" (110, kanban), ...
```

Up to 50 issues can be ranked in a single call. If the issues already occupy the
requested edge, the command reports it and sends nothing. Ranking an issue that is
already at the top is a no-change operation, not an error.

Ranking needs Jira Software (the Agile/Greenhopper plugin) — it uses the Agile API
(`/rest/agile/1.0`), unlike every other command, which lives on `/rest/api/2`. The
rank field is discovered per board, falling back to the instance-wide LexoRank
field, so no custom field ID has to be configured.

### Links

```bash
jira8 issue link-types                                   # list available link types
jira8 issue link MYPROJ-1 MYPROJ-2 --type "Relates"      # relate two issues
jira8 issue link MYPROJ-9 MYPROJ-10 --type "Blocks"      # MYPROJ-9 blocks MYPROJ-10
jira8 issue link A B --type "Relates" --comment "note"   # with an optional comment
```

The first key is the subject of the relation ("OUTWARD *phrase* INWARD"); for symmetric
types like `Relates` the order is irrelevant. `--type` defaults to `Relates`.

```bash
jira8 issue links MYPROJ-9                               # ID, phrase, issue, status, summary
jira8 issue link-delete 55539                            # asks; --yes in scripts
```

`issue links` reads each link from that issue's side: the same link shows as
"blocks MYPROJ-10" on MYPROJ-9 and "is blocked by MYPROJ-9" on MYPROJ-10.

### Comments

```bash
jira8 issue comment-list MYPROJ-123                          # list comments
jira8 issue comment-add MYPROJ-123 --body "Looks good"       # add a comment
jira8 issue comment-edit MYPROJ-123 --id 84887 --body "Fixed typo"
jira8 issue comment-delete MYPROJ-123 --id 84887             # asks for confirmation; --yes skips it
```

### Worklogs

```bash
jira8 issue worklog-list MYPROJ-123                                  # list worklogs
jira8 issue worklog-add MYPROJ-123 --time 2h --comment "Investig."   # add a worklog
jira8 issue worklog-add MYPROJ-123 --time 30m --date 2026-04-15         # 09:00 local time
jira8 issue worklog-add MYPROJ-123 --time 1h --date 2026-04-15T16:30    # or RFC 3339
jira8 issue worklog-delete MYPROJ-123 --id 27705             # asks for confirmation; --yes skips it
```

### Attachments

```bash
jira8 issue attachment add MYPROJ-123 diag.png trace.log       # upload one or more files
jira8 issue attachment list MYPROJ-123                         # list attachments
jira8 issue attachment delete 45821                            # by attachment ID; asks, --yes skips it

# Or attach at create/edit time:
jira8 issue create --summary "Crash on login" --type Bug \
    --attach screenshot.png --attach trace.log
jira8 issue edit MYPROJ-123 --attach extra-evidence.pdf        # attach without touching other fields
```

The three delete commands ask for confirmation on a terminal. Without one
(a script, an agent) they fail with exit 1 unless you pass `--yes`.

Uploads stream from disk so large files do not get buffered in memory. The
upload step is separate from create/edit (Jira's `/issue` endpoint does not
accept files) and is not transactional: if the issue is created but the upload
fails, you get back the new key and the upload error so you can retry with
`issue attachment add`.

### Project metadata

List every project you can browse (with its lead) and query valid values for
issue types, statuses, priorities and fields:

```bash
jira8 project list                        # all projects, idle ones too, with lead and category
jira8 project types                       # issue types available for creation
jira8 project statuses                    # statuses grouped by issue type
jira8 project priorities                  # global priority levels
jira8 project types --project OTHER         # for a different project
jira8 project fields --type Bug           # fields on the create screen, with allowed values
jira8 issue fields MYPROJ-123             # fields editable on this issue
```

### Users

```bash
jira8 user search garcia                  # active users by username, name or email fragment
jira8 user search ana --project MYPROJ    # only users assignable in MYPROJ
jira8 user me                             # the authenticated user
```

`--assignee` and user fields take the **username** (`name`), which is what
`user search` gives you.

### Output format

All commands support `--output json` (or `-o json`) for machine-readable output.
Issues and the answers of create/edit carry `url`, the issue in the browser.

```bash
jira8 open MYPROJ-123            # open it in the browser (prints the URL without a display)
jira8 open MYPROJ-123 -o json    # {key, url}, no browser
```

### Exit codes

| Code | Meaning |
|---|---|
| 0 | success (also a `--dry-run`) |
| 1 | refused by jira8 before sending: unknown name, missing required field, no project, config, file |
| 2 | usage: unknown command or flag, wrong arguments, missing required or conflicting flags |
| 3 | authentication or permission (401, 403) |
| 4 | not found (404) |
| 5 | rejected by Jira (400, 409, other 4xx) |
| 6 | Jira server error (5xx) or rate limit after the retries |
| 7 | Jira not reachable (network, VPN, timeout) |
| 8 | this Jira lacks the endpoint (`issue reindex`) or the importer (`issue import`) |

### Dry run

`--dry-run` on any Jira command prints the requests it would send and sends
none:

```bash
jira8 issue create --type Task --summary "Spike" --markdown --description-file spike.md --dry-run
jira8 issue transition MYPROJ-123 --to Done --field "Resolution=Fixed" --comment "Shipped" --dry-run -o json
```

Reads still go to Jira, so the checks jira8 makes itself (screen fields,
transitions, users, link types, boards) run as usual. The ones Jira only makes
when it receives the write (issue type, priority, required fields on create)
do not, so a clean dry run is not a guarantee. A dry-run create names the new
issue `NEW`; deletes need no `--yes`.

### Markdown and Wiki Markup

Jira Server 8 stores descriptions, comments and worklog comments as Wiki Markup.
jira8 converts in both directions so you can work in Markdown:

```bash
# Write: Markdown in, Wiki Markup sent to Jira
jira8 issue create --summary "Spike" --type Task --markdown --description-file spike.md
jira8 issue comment-add MYPROJ-123 --markdown --body "**Done**, see \`make test\`"
generate-report | jira8 issue comment-add MYPROJ-123 --markdown --body-file -   # from stdin

# Read: Wiki Markup from Jira, Markdown out
jira8 issue view MYPROJ-123 --markdown -o json
jira8 issue comment-list MYPROJ-123 --markdown
```

`--description-file`, `--body-file` and `--comment-file` read the text from a
file, or from stdin with `-`.

Reading produces GitHub-flavoured Markdown and never HTML. What converts:

| Wiki Markup | Markdown |
|-------------|----------|
| `h1.` … `h6.` | `#` … `######` |
| `*bold*`, `_italic_`, `-strike-`, `{{code}}` | `**bold**`, `*italic*`, `~~strike~~`, `` `code` `` |
| `{code:lang}` / `{noformat}` blocks, also when the tag shares a line with text | fenced blocks, content untouched |
| `{quote}`, `bq.` | `>` |
| `*` / `#` lists, nested and mixed (`#*`) | `-` / `1.` lists, indented under the parent's text |
| `\|\|head\|\|` tables, also without a header row | GFM tables (an empty header is added when missing) |
| `[text\|url]`, `[url]`, `[MYPROJ-1]`, `[~user]` | `[text](url)`, `<url>`, `MYPROJ-1`, `@user` |
| `!image.png!`, `!image.png\|thumbnail!` | `![image.png](image.png)` (attachment name, not a URL) |
| `{color}`, `{panel}`, `{anchor}` | removed, their text kept |

Emoticons, `+underline+`, `^sup^`, `~sub~`, `{toc}` and other macros stay
literal. History values (`--with-history`) are never converted.

Writing does the reverse and escapes what Jira would misread: a bare `{x}` (a
macro to Jira) or `[x]` (a link) in prose, and braces, brackets or `-x-`-style
effect markers inside inline code, which Jira otherwise renders even within
`{{…}}`. A list nested under a numbered one becomes `#*`. Write `[~username]`
to mention someone; `@username` is not converted.

Local images in the Markdown are uploaded as attachments and referenced as
`!name.png|alt=…!`, so they render in Jira (and read back as `![alt](name.png)`):

```bash
# bug.md contains ![trace](shots/trace.png): shots/trace.png is attached to the issue
jira8 issue create --type Bug --summary "Crash on save" --markdown --description-file bug.md
```

Relative paths resolve against the Markdown file (or the working directory for
inline text and stdin). Missing files and two different files sharing a name
are reported before anything is written; re-sending the same description does
not attach the same image twice. Image URLs are linked, not uploaded.

To try a conversion offline, without config or Jira:

```bash
jira8 markup md2wiki spec.md
echo 'h2. Title' | jira8 markup wiki2md
```

## Agent skill

The binary embeds a skill document (`SKILL.md`) that teaches a coding agent how
to use jira8: commands, `-o json` output, Markdown conversion, the change
history and the Jira Server 8 pitfalls. Install it where the agent looks for
skills:

```bash
jira8 skill install              # ~/.claude/skills/jira8/SKILL.md
jira8 skill install --repo       # ./.claude/skills/jira8/SKILL.md
jira8 skill show                 # print it
```

`task install` installs the skill together with the binary. After upgrading
jira8 by other means, run `jira8 skill install --force` so the skill matches
the binary. No Jira configuration is needed for these commands.

Any agent with a shell can use jira8 this way; the skill is plain Markdown, so
agents without a skills directory can be pointed at `jira8 skill show`.

### Migrating from v1 (MCP server removed)

v2 drops `jira8 mcp serve` and its tools, resources and prompts: every
capability was already a CLI subcommand, agents with a shell use the CLI, and
keeping two surfaces in sync cost more than it gave. Remove the server from
your client (`claude mcp remove jira`, or the `jira8` entry under `mcpServers`)
and install the skill. If you need the MCP server, stay on
[v1.9.0](https://github.com/carlosprados/jira8/releases/tag/v1.9.0).

## Target

- Jira Server 8.7.1
- REST API v2, plus the Agile API (`/rest/agile/1.0`) for board ranking
- Authentication: Basic Auth (user:password) or Personal Access Token (Bearer)
- Epic and ranking commands additionally require Jira Software (Agile/Greenhopper)

## License

[MIT](LICENSE) © Carlos Javier Prados Hijón
