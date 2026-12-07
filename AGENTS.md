# Orchard Development Guidelines

## Stack-First Rule

**Before using any tool, skill, or workflow, invoke the `orchard-stack-first` skill.** This is non-negotiable. The Orchard stack (graft, canopy, gotreesitter, Orchard platform) is the primary toolchain for all work in this repository.

Concretely:
- `graft` over `git` — git is the mirror
- `buckley commit --yes -min -graft` for all commits
- `canopy` CLI for code analysis before reading code manually
- `graft coord` for multi-agent work
- Orchard API for code intelligence queries

## Skill Integration

When invoking other skills, the stack-first rule applies WITHIN them:

- **brainstorming** — use `canopy callgraph` and `canopy impact` to understand existing code before proposing changes
- **writing-plans** — reference `canopy hotspot` output to identify complexity targets; plan commits via `buckley -graft`
- **executing-plans** — all subagents use `graft coord` with tree species names; all commits via `buckley -graft`
- **systematic-debugging** — use `canopy callgraph --reverse` and `canopy refs` to trace bug origins before proposing fixes
- **dispatching-parallel-agents** — register agents via `graft workon --as`, monitor via `graft coord feed`
- **verification-before-completion** — run `graft coord check` for conflicts, `go build ./...`, `go test ./...`

## Commit Protocol

1. Stage: `graft add <files>` (full entity extraction)
2. Commit: `buckley commit --yes -min -graft` (generates message, graft commit, git mirror, pushes both)
3. If buckley fails on staging: stage manually with `graft add` + `git add`, then `graft commit -m "..."` + `git commit -m "..."`

## Deploy Protocol

1. Set `ORCHARD_REGISTRY` for your target container registry
2. Run `ORCHARD_REGISTRY=<registry> ./scripts/deploy.sh deploy` (builds the single GoSX binary image, pushes `:latest` and `:<sha>`, restarts `deployment/orchard-api`, and verifies rollout status)
3. Verify: `kubectl -n orchard rollout status deployment/orchard-api`

## Agent Names

Subagents use tree species common names: birch, cedar, maple, oak, elm, pine, spruce, fern, holly, cypress, hazel, alder, aspen, willow, juniper, larch, redwood, sequoia, yew, rowan, beech, hickory, poplar, sycamore, chestnut, magnolia, dogwood, hemlock, tamarack, basswood.
