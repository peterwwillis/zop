# Issue Tracking with dingles

**IMPORTANT**: This project uses **dingles** for ALL issue tracking. Do NOT use markdown TODOs, task lists, or other tracking methods.

## Quick Start

- `dingles ready` - Check for ready work
- `dingles create "Title" --description "Details" --priority 0` - Create issue
- `dingles claim <id>` - Claim an issue
- `dingles close <id> --reason "Done"` - Close when done

## Issue Types

- `task` - General work item (default)
- `bug` - Bug report
- `epic` - Large feature with subtasks

## Priorities

- `0` (P0) - Critical
- `1` (P1) - High
- `2` (P2) - Medium (default)
- `3` (P3) - Low
- `4` (P4) - Backlog

## Workflow

1. `dingles ready` - Find unblocked issues
2. `dingles claim <id>` - Claim your task
3. Work on it
4. `dingles close <id> --reason "Done"` - Complete

## Useful Commands

- `dingles list` - List all issues
- `dingles show <id>` - Show details
- `dingles stats` - Statistics
- `dingles tree` - Dependency tree
- `dingles dep add <child> <parent>` - Add dependency

## Rules

- Use dingles for ALL task tracking
- Use `dingles ready` before asking "what should I work on?"
- Link discovered work with `--depends-on`
- Do NOT create markdown TODO lists
