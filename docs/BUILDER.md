# The builder: briefing Claude Code from the Kobo

Reuben writes a brief on the Kobo (control centre → **Claude**) or on the
`/builder` page. Claude Code, running inside the server's own worker
container, builds it on a clone of this repository; a runner tests it,
commits it, pushes it to `main` (so GitHub always has the code), and deploys
it **on the server itself**: the server switches to the new code within
seconds, and a Kobo change is built and signed there and offered to the
device at its next sync. GitHub Actions stands down for those commits and
keeps building everything pushed from anywhere else. Replies continue the
same Claude session. A shipped thread can be undone, which reverts its
commits on `main` (and deploys the revert the same way).

| Piece | File |
|---|---|
| Threads, messages, the API, the `/builder` page | `builder.py` |
| The runner (one brief at a time, in the worker container) | `builder_runner.py`, started from `worker.py` |
| The Kobo screens | `kobo/app/builder.go` (FEATURES.md DEV-13) |
| Claude asks the Kobo for context | `builder_context.py`, `tools/kobo_context.py`, `kobo/app/context.go` (DEV-14) |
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
   pushes to `main` (rebasing once if `main` moved on), deploys it (next
   section) and posts "Shipped <sha> to main …" saying where it went.

A brief runs for at most `BUILDER_TIMEOUT_MIN` minutes (default 60). **Stop**
kills it. A restart in the middle (often a deploy of an earlier brief)
re-queues the thread and resumes the same session with its working tree.

## Deploying on the server

The server is Python: there is nothing to compile, so a new image is only
needed when what the image *installs* changes. For everything else the runner
deploys the commit itself (`live.py`):

- **Server code.** The commit is unpacked, as root, into
  `/app/data/live/<sha>/` (the `builder` user cannot write there) and
  `/app/data/live/current.json` points at it. The web's `gunicorn.conf.py`
  (baked into the image) runs gunicorn from that tree and exits when the
  pointer moves, and Docker starts it again on the new code: a few seconds
  of 502 instead of GitHub's build-push-pull minutes. The worker re-execs into
  the tree at start and exits between jobs (never mid-brief) when the pointer
  moves. The runner waits for `/health` to report the new commit (`"code"`).
- **When it is used.** Only when the change needs nothing new from the image:
  no `Dockerfile`, `requirements*.txt`, compose, `Caddyfile`,
  `gunicorn.conf.py`, `live.py` or `.github/` change in it, nor anywhere
  between the image's commit (`IMAGE_SHA`) and it. Otherwise the commit goes
  the usual way: GitHub builds the image and the server pulls it.
- **The image takes over by itself.** A live tree runs only while its commit
  is newer than the image's (`IMAGE_TIME`, which the Docker build records).
  The next image GitHub builds, from a push made anywhere else or the weekly
  rebuild, contains these commits and is newer, so the server runs the image
  again and the live tree is ignored.
- **GitHub stands down.** The runner adds `Deployed-on-server: yes` to the
  commit message, and `docker-build.yml` skips a push whose head commit
  carries it, so the server is not restarted a second time onto the same code.
  A push from the Mac or the web has no trailer and builds as before.
- **If it does not come up.** No healthy `/health` on the new commit within
  150 seconds: the tree is marked bad, the pointer goes back, and the runner
  reverts the commit on `main` (that revert builds on GitHub as usual) and
  says so in the thread. A tree whose processes crash 4 times in 3 minutes is
  marked bad by the processes themselves and they fall back to the image's
  code. `LIVE_DEPLOY=0` in `.env` turns all of it off (every process runs the
  image, and the builder leaves deploying to GitHub).

**The Kobo app.** When a change touches `kobo/app`, `kobo/kit` or
`kobo/dev/publish` and the update signing key is on the server, the runner
cross-compiles the app (as the `builder` user, with the Go it keeps in the
data volume), signs it in its own root process with the key, and stores it
where `/api/kobo/firmware` serves it; the commit carries
`Kobo-published-on-server: yes` and `kobo-build.yml` skips the whole job (the runner already ran the Go tests and built it). The key is used only if its public half is the
`updatePubKey` in `kobo/app/update.go` as it was *before* the change, so a
brief cannot redirect which key is trusted. Without the key, GitHub publishes
as before. The key goes in `/app/data/secrets/kobo-update.key` (64 hex
characters, the same seed as the `KOBO_UPDATE_KEY` Actions secret; the
directory is root's alone), or `KOBO_UPDATE_KEY` in `.env` (then every
container's environment has it).

## Asking the Kobo for context

Most of what Reuben briefs runs on the Kobo, so Claude can ask the reader for
what it needs to see, one request at a time, each with a reason:

```
python tools/kobo_context.py log 300 --why "the freeze after wake"
python tools/kobo_context.py screen --why "how the card lays out"   # prints the PNG's path
python tools/kobo_context.py state | files --why "..."
python tools/kobo_context.py file library/<id>.json --why "..."
```

- **Request based, least privilege.** Nothing is uploaded in advance. The
  runner opens a token for each Claude run (`BUILDER_CONTEXT_TOKEN`, with
  `BUILDER_CONTEXT_URL`, in Claude's environment) and closes it when the run
  ends; requests still pending then expire. That token can ask and read its
  own run's answers, nothing else (not the device API, not the library). At
  most 4 pending and 40 per thread.
- **The Kobo answers by itself**, after a sync that says requests are
  waiting, and within ~15 seconds while the Claude screen is open on a
  running thread. It decides what it sends: only its data folder (never
  `config.cfg`), no secret-looking names, nothing over 512 KB, text or PNG
  only, the device token scrubbed. A screenshot is of the screen under the
  Claude screen (what Reuben was looking at). The switch at the bottom of the
  Claude screen turns answering off; requests are then refused at once.
- **Reuben sees every request and answer** as step lines in the thread
  ("Asked the Kobo for the last 300 lines of its log: …", "The Kobo sent …").
- If the Kobo does not answer within `--wait` (300 s), Claude is told so and
  carries on; `--id` waits on the same request again.

## How GitHub authentication works here

- **The runner pushes with your token.** `BUILDER_GITHUB_TOKEN` is a
  fine-grained personal access token. The runner hands it to its own `git
  fetch` and `git push` as an HTTP header in that one process's environment
  (`GIT_CONFIG_*`), so it is never written into the clone's config, never in
  Claude's environment, and masked in anything posted to a thread. Commits
  are authored "Listen Later builder" but GitHub shows the push as yours.
- **A push with a personal token triggers Actions**, unlike one with
  Actions' own `GITHUB_TOKEN`; the trailers above are what stop the
  duplicate image and Kobo publish.
- **Pulling images** from GHCR is separate: whatever the server's image
  updater already uses. The builder never touches Docker or the registry.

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
| `LIVE_DEPLOY` | `1` | `0`: no deploying on the server; every process runs the image |
| `BUILDER_DEPLOY` | `1` | `0`: the builder pushes but leaves deploying to GitHub |
| `BUILDER_HEALTH_URL` | `http://web:5000/health` | what the runner waits on after a deploy |
| `BUILDER_KOBO` | `1` | `0`: never publish Kobo builds from the server |
| `KOBO_UPDATE_KEY` | — | the Kobo signing seed (or the file in `/app/data/secrets/`) |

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
