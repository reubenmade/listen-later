# The builder: briefing Claude Code from the Kobo

Reuben writes a brief on the Kobo (control centre → **Claude**) or on the
`/builder` page. Claude Code, running inside the server's own worker
container, builds it on a clone of this repository; a runner tests it,
commits it and pushes it to `main`, and the normal deploy takes it from there
(the server image rebuilds; `kobo/` changes go out as a device update through
`kobo-build.yml`). Replies continue the same Claude session. A shipped thread
can be undone, which reverts its commits on `main`.

| Piece | File |
|---|---|
| Threads, messages, the API, the `/builder` page | `builder.py` |
| The runner (one brief at a time, in the worker container) | `builder_runner.py`, started from `worker.py` |
| The Kobo screens | `kobo/app/builder.go` (FEATURES.md DEV-13) |
| Claude Code and the `builder` user | `Dockerfile` |
| Tests (with a stand-in for Claude Code) | `tests/test_builder.py` |

## Setting it up on the server (once)

Nothing changes in `docker-compose.yml`. Two settings go in `~/listen-later/.env`,
then `docker compose up -d worker` (a restart picks them up).

1. **Claude.** Either of:
   - On any computer signed in to Claude Code, run `claude setup-token` and
     put what it prints in `.env` as `CLAUDE_CODE_OAUTH_TOKEN=...`. This runs
     on your Claude subscription. (The same thing the appraisals app uses.)
   - Or log in inside the container, once; the login is kept in the data
     volume and survives image updates:

     ```
     docker compose exec -u builder -e CLAUDE_CONFIG_DIR=/app/data/builder/claude \
         worker /home/builder/.local/bin/claude
     ```

     then `/login` and follow the link, and `/exit`.

   `ANTHROPIC_API_KEY` (which the curator uses) is deliberately **not** passed
   to Claude Code, so briefs never bill the API by accident. To pay per use
   instead of the subscription, set `BUILDER_ANTHROPIC_API_KEY`.

2. **GitHub.** A fine-grained personal access token for
   `reubenmade/listen-later` only, with **Contents: read and write** (add
   **Workflows: read and write** if briefs may touch `.github/workflows/`).
   Put it in `.env` as `BUILDER_GITHUB_TOKEN=...`. A push made with a personal
   token triggers the build workflows exactly like a push from your Mac.

Check: open `/builder`. The line under the title says **Ready** once the
runner's heartbeat arrives (within 15 seconds of the worker starting), or
says what is missing. The worker log has `builder: runner started (...)`.

## What it can and cannot touch

- Claude Code runs as the unprivileged `builder` user, with
  `--permission-mode bypassPermissions` (it may run anything *as that user*).
  Its environment holds no server secret except its own Claude token: not
  `SECRET_KEY`, `ADMIN_PASSWORD`, `API_KEY`, `ANTHROPIC_API_KEY` or the GitHub
  token.
- At start the runner makes the database, its `-wal`/`-shm`, the log and
  the retained PDFs readable by root only, so the `builder` user cannot read
  the library.
- The GitHub token is used only by the runner's own `fetch` and `push`, and
  travels in that process's environment; it is never written into the
  clone's git config.
- The API that starts threads takes the Kobo's device token or the admin
  login, like the rest of the device API. Anyone holding the device token
  can therefore brief a change that deploys. Keep that token on the device.

## What the runner does with a brief

1. Brings the clone at `/app/data/builder/repo` to the tip of `main`
   (`fetch`, `reset --hard`, `clean`).
2. Runs `claude -p --output-format stream-json` with the brief and a short
   set of rules (read CLAUDE.md, run the tests, do not commit, write the
   commit message to `.git/builder-commit-msg`, ask one question if the brief
   is ambiguous, reply in plain prose for an e-ink screen). Each tool call
   streams into the thread as a step line.
3. Nothing changed: the thread is **Claude replied** (often a question).
4. Something changed: the **gate**. `pytest tests` always, and the Kobo app's
   Go tests (`go test -tags sim .` in `kobo/app`) when `kobo/app` or `kobo/kit`
   changed; Go is downloaded into `/app/data/builder/go` the first time. A
   failing test only counts if it fails twice and does not also fail on
   `main` (checked in a separate worktree): `tests/test_curator.py` is flaky
   on `main` as of 2026-12-03. Failures go back to Claude once; if they still fail,
   nothing ships and the diff is kept in `/app/data/builder/patches/`.
5. Commits as "Listen Later builder" (folding in anything Claude committed),
   pushes to `main` (rebasing once if `main` moved on), and posts
   "Shipped <sha> to main".

A brief runs for at most `BUILDER_TIMEOUT_MIN` minutes (default 60). **Stop**
kills it. A restart in the middle (often a deploy of an earlier brief)
re-queues the thread and resumes the same session with its working tree.

## Settings

| Variable | Default | |
|---|---|---|
| `CLAUDE_CODE_OAUTH_TOKEN` | — | Claude on the subscription (or log in once, above) |
| `BUILDER_GITHUB_TOKEN` | `GITHUB_TOKEN` | push access to the repository |
| `BUILDER_RUNNER` | `1` | `0` turns the runner off |
| `BUILDER_MODEL` | Claude Code's default | e.g. `claude-opus-5-5` |
| `BUILDER_TIMEOUT_MIN` | `60` | per run |
| `BUILDER_REPO` / `BUILDER_BRANCH` | `reubenmade/listen-later` / `main` | |
| `BUILDER_ANTHROPIC_API_KEY` | — | bill the API instead of the subscription |
| `BUILDER_DIR` | `/app/data/builder` | clone, Claude's login and sessions, Go, patches |

## When something goes wrong

- **"Not ready: Claude Code is not installed in this image"**: the build could
  not reach claude.ai; the next image build (any push, or the weekly
  rebuild) tries again.
- **"Not ready: the builder is not running on the server"**: no heartbeat;
  look at `docker compose logs worker`.
- **A thread says "Not shipped"**: the message says why; reply in the thread
  to have Claude try again, or pick the diff out of `patches/`.
- **A bad change shipped**: **undo** in the thread (or on the page), which
  pushes a revert. If the server is too broken to answer, revert on GitHub
  as usual.
