# amux v0.1.0 Release Plan

Decided with the user in a grilling session. Executable top to bottom; each phase
leaves the repo in a shippable state. Source of truth for scope: this file.
Spec: [../SPEC.md](../SPEC.md) · Implementation plan: [plan.md](./plan.md)

## Shared understanding

| Decision | Answer |
|---|---|
| Release | v0.1.0: TUI design pass first, then verify, tag, publish |
| TUI pass | Full review-and-fix: polish + interaction changes where warranted, README/keymap docs updated |
| Verification | Uncached gate + scripted `daemon restart --force` then `restore`; human-only checks go on a checklist in the release notes |
| Artifact | github.com/ibro-3/amux, public, MIT, annotated **signed** tag `v0.1.0`, GitHub release + committed `CHANGELOG.md` |
| Release notes | Hand-written highlights + generated changelog from conventional commits |
| CI gate | Push `main`, wait for the macOS workflow to be green, only then tag |
| Signing | Dedicated SSH signing key generated for this release, registered on GitHub |
| Deferred | All v0.2 items (hook adapters, auto-restart, tags/groups) stay out of scope |

Starting facts: gate green (gofmt/vet/`go test -race`), clean tree, no tags, no
remote, `gh` authenticated as `ibro-3`, git 2.56, Go 1.27.5.

## Phase 1 - TUI design pass

- [ ] Audit `internal/tui/` (app, sidebar, preview, actions, keymap, fan-out) against
      the tui-design principles: hierarchy, spacing, alignment, color use, borders,
      badge legibility, resize handling, empty/loading/error states, key discoverability.
- [ ] Report findings before fixing: problems, not just improvements, with before/after
      reasoning for each proposed change.
- [ ] Fix visuals and interaction where the review justifies it. If the review finds
      structural (architecture-level) problems, stop and report before expanding scope.
- [ ] Update README keybindings and any affected docs.
- [ ] Keep model unit tests green; add headless snapshot tests for changed screens.
- [ ] One commit per concern.

**Done when:** review findings addressed or explicitly deferred, `go test -race ./internal/tui/` green,
README matches the actual keymap.

## Phase 2 - Verification

- [ ] `gofmt -l .` empty.
- [ ] `go vet ./...` clean.
- [ ] `go test -race -count=1 ./...` (uncached) green.
- [ ] Write a runnable scripted checkpoint: fake agent session → `daemon restart --force`
      → `restore` → assert the session returns under its name with worktree/resume args.
      Land it as a test, not a one-off shell transcript.
- [ ] Tick Task 23 and any checkpoints in [plan.md](./plan.md) that now have evidence.
- [ ] Collect the remaining human-only checks into the release-notes checklist.

**Done when:** the uncached gate and the restore checkpoint pass, and plan.md reflects reality.

## Phase 3 - Release prep

- [ ] Add `LICENSE` (MIT).
- [ ] Add `CHANGELOG.md` (Keep a Changelog format, v0.1.0 entry: highlights + generated
      changelog from conventional commits).
- [ ] Update the README install line to
      `go install github.com/ibro-3/amux/cmd/amux@v0.1.0`.
- [ ] Draft the release notes and show them to the user before anything is published.
- [ ] Generate the signing key:
      `ssh-keygen -t ed25519 -f ~/.ssh/id_ed25519_signing -C "amux release signing"`
      (no passphrase so signing stays non-interactive - the user was told and did not object).
- [ ] Configure the repo: `git config --local gpg.format ssh`,
      `git config --local user.signingkey ~/.ssh/id_ed25519_signing.pub`.
- [ ] Register the public key on GitHub:
      `gh api user/ssh_signing_keys -f title="amux release signing" -f key="$(cat ~/.ssh/id_ed25519_signing.pub)"`.

**Done when:** notes approved by the user and the key is registered as a GitHub signing key.

## Phase 4 - Repository and CI

- [ ] `gh repo create ibro-3/amux --public --source . --remote origin --push`.
- [ ] Watch the macOS workflow (`gh run watch`); on failure fix, re-push, repeat.
- [ ] Verify the macOS workflow is green on the pushed `main`.

**Done when:** `main` is pushed and the macOS CI run is green.

## Phase 5 - Tag and publish

- [ ] `git tag -s v0.1.0 -m "amux v0.1.0"` and `git push origin v0.1.0`.
- [ ] `gh release create v0.1.0 --title "amux v0.1.0" --notes-file <approved notes>`.
- [ ] Verify: release page content, tag signature and verified badge on GitHub.

**Done when:** the GitHub release exists with the approved notes and the tag shows as verified.

## Manual checklist (for the release notes)

Human-only checks carried from [plan.md](./plan.md); the release notes list them as
"verify by hand" rather than claiming them:

- [ ] Spike findings reviewed
- [ ] Attach to a session running vim leaves the terminal intact (`stty -a` unchanged)
- [ ] Full daily loop in the TUI with two real agents
- [ ] Real-agent waiting detection looks sane (no false `waiting` during long tool calls)
- [ ] Fan-out reaches three real sessions with a per-target report

## Risks

| Risk | Mitigation |
|---|---|
| macOS CI surfaces platform-specific failures | Fix loop in Phase 4 before the tag exists |
| GitHub rejects the new signing key | Verify with `gh api user/ssh_signing_keys` right after registration; fall back to an annotated unsigned tag only with the user's consent |
| TUI pass grows beyond interaction-level changes | Report structural findings and wait for a decision |
| Unchecked manual items ship unverified | They appear verbatim on the release notes checklist |
