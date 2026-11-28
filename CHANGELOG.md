# Changelog

Notable changes to WhatTheDock. Versions follow the git tags; patch releases that
only re-cut a build are folded into the nearest entry.

## [Unreleased]

### Added
- WhatTheDock has an app icon. The release installer adds it and a launcher
  entry under `~/.local/share` on Linux (a `WhatTheDock.desktop` you already
  have is left alone), and `whatthedock install-desktop` does the same after
  `go install`.
- `l` on a stack row shows the merged, service-tagged logs of every service in
  the stack (filter, pause, follow and copy work as usual).
- Pause/unpause (`Alt+p`) and kill (command palette) for the selected container.
- Curate Docker images: `Enter` on an image opens the create form for a Docker
  container prefilled with that image and a suggested name. The curator used to
  be delete-only, with no way to run what it lists.
- Dashboard: `s` sorts the list by name, CPU, memory, or network (heaviest
  first), and the header marks the active column. The highlight follows its
  container when a refresh reorders the rows.
- Dashboard: the header is now four stat cards (CPU, MEM, NET, FLEET) with
  heat-tinted borders that pulse on refresh and a segmented status bar; small
  terminals keep the compact summary.
- Dashboard: `g` groups containers under a header per Compose stack, with a
  per-stack rollup of counts, CPU, memory and attention.
- Dashboard: UP and RST columns show each container's uptime and restart count
  (the count is inspected every 30 seconds, not every poll), rows are banded,
  and the selected row is washed with the accent colour.
- Dashboard: the bottom row names the containers that need attention, with the
  reason.
- Dashboard: every Graph style now redraws the CPU, memory and network columns of
  the container list (before, only network and memory changed, and CPU never
  did). `gauge` and `bars` fill a bar with the latest value (thin, or chunky
  with eighth-cell precision); `wave`, `blocks` and `braille` draw the recent
  history of each metric.
- Settings has an **About** section with **About WhatTheDock** (the About screen;
  `Esc` returns to Settings) and **View changelog**, which shows this file
  (bundled into the binary) in a scrollable overlay.
- Inspector: `Enter` on **Restart** opens a picker (`no`, `always`,
  `unless-stopped`, `on-failure`) that changes the container's restart policy in
  place. `Enter` on the new **Limits** rows (CPU, Memory) edits the limit in place
  (`0.5`/`2` cores; `512m`/`1g`/bytes). `0` asks Docker to remove a limit; Docker
  can ignore that on an in-place update, so the app re-inspects the container
  and reports it if the old value is still there.
- Curate Docker networks and volumes: `N` creates one. A network can also take a
  subnet and gateway (checked before anything is sent).
- Curate Docker networks, volumes and images: `a` selects every unused item (and
  clears them again), so `a` then `d` prunes after the usual confirmation.
- Curate Docker images: `i` shows an image's size, creation time and layer
  history (the Dockerfile step behind each layer).
- Curate Docker images: `p` pulls an image, showing per-layer progress. A bare
  repository (`nginx`, `linuxserver/radarr`) lists its tags from the registry so
  you can pick one; `repo:tag` pulls directly. Registries using the standard v2
  token (Bearer) or Basic authentication are supported. `Ctrl+L` at the prompt saves a registry
  login in the OS keychain; it is used for tag listing and for every later pull
  from that registry (including Replicate and create), so private images work.
- Compose catalog: `G` clones a Git repository (shallow), lists its Compose
  files, and adds the one you pick as a draft. Needs `git` on the machine running
  WhatTheDock.
- Compose catalog: `U` re-fetches a Git-imported entry from its repository,
  shows a diff, and updates the entry on confirmation. Entries now remember
  their repository URL and file path.
- `t` opens an app-template picker (Nginx, PostgreSQL, MariaDB, Redis, MinIO,
  Grafana, Prometheus, Uptime Kuma, Vaultwarden, Jellyfin, Adminer, Whoami) that
  opens the create form prefilled. A `templates.json` next to the settings file
  in Portainer's v2 format adds more. Built-in secrets are left blank.
- `E` shows recent Docker events (start, die, restart, health…) with container
  names, newest first. In memory since launch; cleared on system switch.
- Docker Hub's pull rate-limit error now says what to do (save a docker.io
  login). Tag lists follow the registry's pagination. Raising a container's
  memory limit above its swap limit now updates swap too, so Docker no longer
  rejects it.

### Changed
- Settings is restyled after TideMail's: a quiet sidebar with the active section
  in capitals, rows marked by a left rail instead of a highlight bar, `●`/`○`
  toggles, `‹›` on values you cycle, and a one-line description under every
  setting.

### Fixed
- An empty argument in a container's command was dropped when the command was
  shown or edited as text (`a "" b` became `a b`); it is quoted now so it
  round-trips.
- After a theme change the FLEET card and the help legend kept the default
  theme's status colors.
- The update check read GitHub's release JSON with no size limit; it is capped
  at 1 MiB like the binary and signature downloads.
- Restoring or pruning Compose backups found nothing when the compose file's path
  contained `[`, `]`, `*` or `?`.
- Confirming an edit of a Compose service with nothing changed rewrote the
  compose file from the copy read when the form opened, undoing any edit made to
  the file in between. It now just brings the service up.
- A Compose service with a container-only port (`"80"`, `80/udp`,
  `127.0.0.1::80`) or an anonymous volume (`/data`) loaded into the edit form
  but could never be applied. Those entries stay out of the form and are left
  untouched in the file.
- Editing an adopted container over SSH could have fields you had already typed
  into replaced by the live container's values when the file check returned.
- Ranged port bindings (`8000-8010/tcp`) showed up as container port 0 in Edit
  and Clone; they are expanded to one entry per port.
- The command palette's Delete skipped the multi-service stack warning that the
  `D` key shows.
- `Ctrl+C` did nothing in the shutdown/reboot confirm; it now cancels, like `Esc`.
- Keychain SSH systems with no username sent an empty one and failed to log in;
  the current OS user is used, as the `ssh` command does.
- Container memory on cgroup v1 subtracted `inactive_file` instead of
  `total_inactive_file`; it now matches `docker stats`.
- Copy/paste and clone dropped an `on-failure` restart policy's retry cap; it is
  kept now unless you change the policy. A pasted container with no restart
  policy also stays "no restart" instead of becoming `unless-stopped`.
- Editing a Compose service's ports or volumes deleted every entry the form
  can't show (a container-only `target: 80` port, an anonymous or tmpfs volume)
  and the extras on long-form entries you hadn't touched. Only entries you
  removed or changed are rewritten now.
- Editing a service defined in both the base file and a leftover override
  reverted every setting only the override had. The override's fields are folded
  into the base (ports and volumes added, environment merged by name), and an
  override that still holds keys the form doesn't manage is kept without the
  fields that moved. Local and SSH.
- Adding a system after deleting one could reuse an ID that was still in use,
  and with it the same tunnel socket and keychain entry. New systems get an
  unused ID, and a duplicate is refused before anything is written to the
  keychain.
- Switching a system off keychain auth, or deleting it after that, left its
  stored password behind. Both now remove it.
- Env values named like `STRIPE_KEY`, `ENCRYPTION_KEY`, `DATABASE_URL`,
  `REDIS_URL` or `MONGO_URI` were not masked in a copied container's preview.
- Pasting or editing a container could turn a volume whose source looks like a
  path into a bind mount; unchanged mounts keep their recorded type.
- Keychain SSH can verify a saved host key when `known_hosts` also contains an
  `ssh-mldsa44-ed25519` host key.
- `Alt+r` (restart) never fired: the key handler matched `r` and then checked
  for Alt, but Bubble Tea reports the key as `alt+r`.
- Dashboard: fleet RAM summed every container's limit, so containers without a
  limit (which report the host's total) counted the whole machine once each. It
  now shows the host's capacity once.
- Dashboard: the bottom row said "all healthy" while the header counted an
  UNHEALTHY container. Unhealthy and restarting containers now count as needing
  attention.
- Dashboard: fleet CPU is shown as a share of the whole machine, with the core
  count, instead of a sum of per-core percentages.
- Container CPU% was a lifetime average, not current load: Docker's one-shot
  stats carry no previous sample, so it divided the container's CPU time since
  start by the host's uptime. CPU is now measured against the previous poll of
  the same container (the first poll of a container shows 0%).
- Logs could show garbage or lose their first characters on a line: the
  multiplexed stdout/stderr stream was un-framed by guessing per line, which
  broke whenever a frame header's length byte happened to be a newline. Logs are
  now demultiplexed properly (TTY containers pass through untouched), and a log
  line over 1 MiB is split instead of silently ending the stream.
- The keychain-mode SSH tunnel never recovered after a network drop or
  sleep/wake: the local socket stayed up, so the dead connection was reused until
  the app restarted. It now reconnects on its own (re-reading the password from
  the keychain), and opening a channel on a stalled connection times out.
- The keychain-mode SSH handshake had no timeout when the caller's context had no
  deadline, so a server that accepted the connection and went silent hung the
  app at startup. It is now bounded to 10 seconds.
- Editing, creating, deleting or restoring a Compose file reset its permissions to
  `0644`, making a `0600` file with secrets world-readable, and replaced a
  symlinked file with a regular one. The original mode is now kept (remotely via
  `cp -p`) and writes go through a symlink to its target.
- Keychain-mode SSH failed with `knownhosts: key mismatch` for a trusted host
  whenever the server negotiated a different host-key type (say ECDSA) than the
  one in `known_hosts` (say ed25519). It now retries once, offering only the key
  types `known_hosts` has for that host, as OpenSSH does. A genuinely changed key
  of the same type is still refused.
- An SSH tunnel whose remote end refuses the Docker socket (the remote user isn't
  in the `docker` group) showed only `connection reset by peer`; the status line
  now says the remote socket refused the connection and what to check.

### Changed
- Settings is now a split panel: a section list on the left and the selected
  section's rows on the right. `Esc` leaves the rows first, then closes.
- Graph style `wave` is now a smoothed trend whose older samples fade, in the
  Dashboard and the Stats pane. Its old glyph list was not monotonic, so a bigger
  value could draw shorter than a smaller one.

## [0.1.29] - 2026-10-18

### Fixed
- Stuck "connecting" status, clipped help text, placeholder image, and the
  start/stop label.
- Non-socket paths are preserved; resource curators scroll.

## [0.1.28] - 2026-09-13

### Added
- Restore-last-compose-backup action.
- Secret and recovery hygiene checks in `doctor`.
- Shutdown/reboot of a host now requires typing the host name to confirm.
- End-to-end tests for the dangerous Compose edit seams.

### Fixed
- Paste failures for missing bind mounts and host networking; errors are surfaced.
- System-id collisions, download caps, and compose parsing bugs.
- Update client no longer caps downloads; the signing key matches the baked
  verifier, with a preflight against drift.
- Batch of data-loss bugs; Compose applies are now recoverable.
- Compose edit dirty tracking replaced with a baseline-based model.

## [0.1.27] - 2026-09-13

### Changed
- README and docs refreshed for the current app.

## [0.1.26] - 2026-09-12

### Added
- The UI follows the Omarchy desktop theme, and every widget obeys it.
  `OMARCHY_DIR` overrides the theme-color resolver.

### Changed
- Dashboard highlight appears only after navigation, rail-only.

## [0.1.24] - 2026-09-11

### Added
- `whatthedock doctor` diagnostic command.
- CPU gauge, braille-dot level coloring, and longer stats history with peak labels.

### Fixed
- Compose service edits silently discarding changes or wiping the base file.
- IPv6 port parsing and env whitespace loss in create/edit/paste.
- Published ports duplicated as exposed-only in Container Clipboard yank.
- Unsafe remove-before-create sequence when replicating a standalone container.
- Remote SSH Compose operations hanging or failing on auth.
- `start.sh` silently tunneling to a hardcoded remote host.

## [0.1.23] - 2026-08-28

### Added
- Container Clipboard, real field editing, and host shutdown/reboot.
- Missing bind-mount sources are redirected to a placeholder on paste.
- Copy the full app log from the overlay.
- Command palette organized into labeled categories.
- Dashboard eye candy: mood strip, fleet sparklines, hot-row tint.

### Fixed
- Leaked Compose labels on paste and gutted Adopt YAML.

## [0.1.21] - 2026-08-24

### Added
- Docker image and Compose catalog curation workflows.

### Changed
- Dashboard graphs are color-graded; ANSI codes are stripped from log lines.

## [0.1.17 – 0.1.20] - 2026-08-20 to 2026-08-22

### Added
- Create Stack: a multi-service compose paste deploys whole.
- Delete Stack, mirroring Edit Stack entry points.
- Compose catalog workflow.

### Changed
- Simpler stack tree; the topbar counts only multi-container stacks.
- Inspector mounts are sorted so they stop reshuffling.

## [0.1.8 – 0.1.16] - 2026-08-19

### Added
- Keychain SSH auth mode for non-interactive connections.
- Space toggles live/paused log tailing; live inline log filter; `L` expands logs.
- Install progress on the update popup.

### Fixed
- Password-auth SSH systems no longer hang launch.
- Create failures keep the form instead of losing it.
- Topbar wrapping and multi-line error mangling.

## [0.1.5 – 0.1.7] - 2026-08-17 to 2026-08-18

### Added
- Self-update, AI-assisted problem analysis, app log, and Compose adoption.
- Full-screen fleet Dashboard (`d`), bars and gauge graph styles, and a
  "start in dashboard" setting.

## [0.1.0 – 0.1.4] - 2026-08-13 to 2026-08-16

### Added
- Managed Docker systems, container/Compose creation, Ripple Compose editor.
- Delete, Replicate, Clone, and in-place edit (`m`) for containers and services.
- Exec shell into running containers; SSH tunnel reconnect on stale sockets.
- Status-bar spinner and real pull progress.
- Initial TideDock vertical slice, renamed WhatTheDock.
