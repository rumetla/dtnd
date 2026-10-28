# 0001. Record decisions as ADRs with sourced evidence

- Status: Accepted
- Date: 2026-10-28

## Context

BLG4901E is judged on the design argument as much as the code. Decisions made
in week 1 get questioned in week 12, often by someone who was not there.

## Decision

Every decision a reviewer could reasonably question gets a short record in
`docs/adr/`, numbered in order and never deleted. A reversed decision gets a
new record that supersedes the old one.

Each record has: Context, Decision, Evidence (sourced / measured / judgement,
see the [index](README.md)), Counterarguments, Consequences, Revisit when.

## Counterarguments

- **Overhead.** Writing records costs time in an 11-week project. Response:
  keep each to about one page; the report's design chapter is assembled from
  them, so the time is not extra.
- **Records go stale.** Response: a record is a snapshot of why, not
  documentation of what. Code review checks that a change contradicting an
  accepted record comes with a superseding one.

## Revisit when

Never; this is the process itself.
