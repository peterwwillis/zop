# Issue Tracking with dingles

**IMPORTANT**: This project uses **dingles** for ALL issue tracking. Do NOT use markdown TODOs, task lists, or other tracking methods.

## Quick Start

- `dingles ready` - Check for ready work
- `dingles create --commit --description "Details" --priority 0 "Title"` - Create issue and commit to Git
- `dingles claim <id>` - Claim an issue
- `dingles update --comment "progress update" <id>` - Add a progress comment
- `dingles close --reason "Done" <id>` - Close issue when done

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
3. Work on it, adding progress comments: `dingles update --comment "Found root cause" <id>`
4. `dingles close --commit --reason "Done" <id>` - Complete
## Useful Commands

- `dingles list` - List all issues
- `dingles show <id>` - Show details (includes comments)
- `dingles update --comment "text" <id>` - Add a comment
- `dingles update --comment-file path <id>` - Add comment from file
- `dingles update --author ai --comment "text" <id>` - Add comment as AI agent
- `dingles stats` - Statistics
- `dingles tree` - Dependency tree
- `dingles dep add <child> <parent>` - Add dependency

## Rules

- Use dingles for ALL task tracking
- Create issues when discovering new work.
- Use `dingles ready` before asking "what should I work on?"
- Use `--depends-on` to link discovered work and prevent duplicating effort.
- Add progress comments as work proceeds with `dingles update --comment`.
- Always close issues when finished.
- Do NOT create markdown TODO lists
- **Never read or handle dingles jsonl files directly. Only use the dingles cli tool.**
- **Never check out or switch to any dingles-related branch (e.g. an "issues" branch).**
  Issues are managed only through the `dingles` CLI from your normal working branch.
