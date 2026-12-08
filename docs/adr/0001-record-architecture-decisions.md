# 0001. Record architecture decisions

Status: Accepted (2026-12-08)

## Context
The plan ([PLAN.md](../PLAN.md)) fixes a few decisions up front (§9), and
building v0.1 forces more. Contributors need to know why things are the way
they are without reading old chat logs or commit messages.

## Decision
Keep architecture decision records in `docs/adr/`, one Markdown file per
decision, numbered, with the sections *Context*, *Decision* and
*Consequences*. Records are immutable once accepted: a change of mind is a new
record that supersedes the old one.

## Consequences
Small overhead per decision. The index in `README.md` is the entry point.
