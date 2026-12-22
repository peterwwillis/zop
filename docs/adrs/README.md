# Architecture Decision Records

Record decisions that shape the codebase or the way it is built and shipped in
this directory, one file per decision:

```
docs/adrs/NNNN-short-kebab-title.md
```

Number them in order (the next free integer). Keep the template below: a reader
must be able to see what was decided, why, and what was given up. A decision
that is later replaced gets `Status: Superseded by NNNN-…` and is not deleted.

Template:

```markdown
# NNNN. Short title

## Status

Accepted | Superseded by NNNN-… | Proposed

## Context

What problem or constraint forced a decision.

## Decision

What we will do.

## Consequences

What becomes easier, what becomes harder, and what we deliberately give up.
```

## Index

| ADR | Title |
|-----|-------|
| [0001](0001-release-process.md) | Release process: one convergent publisher, gated artifacts, content-verified releases |
