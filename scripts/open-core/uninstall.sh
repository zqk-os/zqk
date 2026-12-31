#!/bin/sh
# ZQK Uninstaller — clean removal with optional data preservation.
#
# Usage:
#   ./scripts/uninstall.sh [flags]
#   curl -fsSL https://zqk.dev/uninstall.sh | sh -s -- --yes
#
# Flags:
#   --dry-run             Preview all removals without modifying disk
#   --yes, -y             Non-interactive full removal (respects --keep-* flags)
#   --keep-process        Preserve .zqk/process/ (goals, BLIs, requirements, criteria)
#   --keep-config         Preserve config/ and ~/.config/zqk/ (keys & approvers)
#   --keep-ide-rules      Preserve .agents/, .cursor/, .claude/, .mcp.json, *.rules
#   --keep-binary         Preserve zqk and zgrep executables
#   --project-dir=<path>  Target project directory (default: .)
#   --user-home           Also remove user-home ~/.zqk, ~/.local/bin/zqk, ~/.config/zqk
set -e

DRY_RUN=0
ASSUME_YES=0
KEEP_PROCESS=0
KEEP_CONFIG=0
KEEP_IDE_RULES=0
KEEP_BINARY=0
INCLUDE_USER_HOME=0
PROJECT_DIR="."

for arg in "$@"; do
  case "$arg" in
    --dry-run) DRY_RUN=1 ;;
    --yes|-y) ASSUME_YES=1 ;;
    --keep-process) KEEP_PROCESS=1 ;;
    --keep-config) KEEP_CONFIG=1 ;;
    --keep-ide-rules) KEEP_IDE_RULES=1 ;;
    --keep-binary) KEEP_BINARY=1 ;;
    --user-home) INCLUDE_USER_HOME=1 ;;
    --project-dir=*) PROJECT_DIR="${arg#--project-dir=}" ;;
    --help|-h)
      sed -n '2,16p' "$0" | sed 's/^# \{0,1\}//'
      exit 0
      ;;
    *)
      echo "Unknown flag: $arg" >&2
      exit 1
      ;;
  esac
done

if [ -z "$PROJECT_DIR" ] || [ "$PROJECT_DIR" = "/" ] || [ ! -d "$PROJECT_DIR" ]; then
  echo "Error: invalid --project-dir: $PROJECT_DIR" >&2
  exit 1
fi
PROJECT_ROOT="$(cd "$PROJECT_DIR" && pwd)"
if [ "$PROJECT_ROOT" = "/" ] || [ "$PROJECT_ROOT" = "$HOME" ]; then
  if [ "$PROJECT_ROOT" = "$HOME" ]; then
    INCLUDE_USER_HOME=1
  else
    echo "Error: refusing to operate on /" >&2
    exit 1
  fi
fi

if [ "$ASSUME_YES" = "0" ] && [ -t 0 ] && [ -t 1 ]; then
  echo "========================================================================"
  echo "ZQK Uninstaller — Target: $PROJECT_ROOT"
  echo "========================================================================"
  printf "Preserve .zqk/process/ (task & requirement history)? [y/N]: "
  read -r ans || ans="n"
  case "$ans" in y|Y|yes|YES) KEEP_PROCESS=1 ;; esac

  printf "Preserve config/ and ~/.config/zqk/ (keys & config)? [y/N]: "
  read -r ans || ans="n"
  case "$ans" in y|Y|yes|YES) KEEP_CONFIG=1 ;; esac

  printf "Preserve IDE rules & MCP configs (.cursor/, .agents/, .mcp.json)? [y/N]: "
  read -r ans || ans="n"
  case "$ans" in y|Y|yes|YES) KEEP_IDE_RULES=1 ;; esac

  printf "Also remove user-home ~/.zqk and ~/.local/bin/zqk? [y/N]: "
  read -r ans || ans="n"
  case "$ans" in y|Y|yes|YES) INCLUDE_USER_HOME=1 ;; esac
fi

_rm_path() {
  target="$1"
  if [ -z "$target" ] || [ "$target" = "/" ] || [ "$target" = "$HOME" ]; then
    return 0
  fi
  if [ -e "$target" ] || [ -L "$target" ]; then
    if [ "$DRY_RUN" = "1" ]; then
      echo "[dry-run] remove $target"
    else
      rm -rf "$target"
      echo "removed $target"
    fi
  fi
}

# Stop running daemons in project if zqk is present
for bin_cand in "$PROJECT_ROOT/bin/zqk" "$(command -v zqk 2>/dev/null || true)"; do
  if [ -n "$bin_cand" ] && [ -x "$bin_cand" ]; then
    if [ "$DRY_RUN" = "1" ]; then
      echo "[dry-run] stop zqk daemons via $bin_cand"
    else
      (cd "$PROJECT_ROOT" && "$bin_cand" daemon stop >/dev/null 2>&1 || true)
    fi
    break
  fi
done

# 1. Project .zqk/ directory
if [ -d "$PROJECT_ROOT/.zqk" ]; then
  if [ "$KEEP_PROCESS" = "1" ]; then
    for entry in "$PROJECT_ROOT/.zqk"/* "$PROJECT_ROOT/.zqk"/.*; do
      base="$(basename "$entry")"
      case "$base" in
        .|..|process) continue ;;
      esac
      _rm_path "$entry"
    done
    echo "preserved $PROJECT_ROOT/.zqk/process"
  else
    _rm_path "$PROJECT_ROOT/.zqk"
  fi
fi

# 2. Project config/
if [ "$KEEP_CONFIG" = "0" ]; then
  _rm_path "$PROJECT_ROOT/config/zqk.yaml"
else
  echo "preserved $PROJECT_ROOT/config/"
fi

# 3. Project binaries
if [ "$KEEP_BINARY" = "0" ]; then
  for b in zqk zgrep zqk-amb zqk-mcp-ide-adapter zqk-overseer zqk-pw zqk-sched; do
    _rm_path "$PROJECT_ROOT/bin/$b"
  done
  if [ -d "$PROJECT_ROOT/bin" ] && [ -z "$(ls -A "$PROJECT_ROOT/bin" 2>/dev/null)" ]; then
    _rm_path "$PROJECT_ROOT/bin"
  fi
fi

# 4. IDE rules, hooks & MCP configs
if [ "$KEEP_IDE_RULES" = "0" ]; then
  for p in .agents .agent .cursor .cursorrules .claude .claude.json .cline .clinerules .codeium .ide .iderules .windsurfrules .mcp.json .grok .roo .roorules ANTIGRAVITY.md OLLAMA.md ZQK_GETTING_STARTED.md; do
    _rm_path "$PROJECT_ROOT/$p"
  done
  # Remove ZQK-managed git hooks only if they reference ZQK
  for hk in pre-commit pre-push; do
    hk_path="$PROJECT_ROOT/.git/hooks/$hk"
    if [ -f "$hk_path" ] && grep -q "ZQK" "$hk_path" 2>/dev/null; then
      _rm_path "$hk_path"
    fi
  done
fi

# 5. Optional user-home cleanup
if [ "$INCLUDE_USER_HOME" = "1" ] && [ -n "${HOME:-}" ]; then
  if [ "$KEEP_PROCESS" = "1" ] && [ -d "$HOME/.zqk/process" ]; then
    for entry in "$HOME/.zqk"/* "$HOME/.zqk"/.*; do
      base="$(basename "$entry")"
      case "$base" in .|..|process) continue ;; esac
      _rm_path "$entry"
    done
  else
    _rm_path "$HOME/.zqk"
  fi
  if [ "$KEEP_CONFIG" = "0" ]; then
    _rm_path "$HOME/.config/zqk"
  fi
  if [ "$KEEP_BINARY" = "0" ]; then
    _rm_path "$HOME/.local/bin/zqk"
    _rm_path "$HOME/.local/bin/zgrep"
    _rm_path "/usr/local/bin/zqk"
    _rm_path "/usr/local/bin/zgrep"
  fi
fi

echo "ZQK uninstall complete."
