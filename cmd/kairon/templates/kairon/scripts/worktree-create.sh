#!/bin/bash

# Colors for output
GREEN='\033[0;32m'
BLUE='\033[0;34m'
RED='\033[0;31m'
YELLOW='\033[0;33m'
NC='\033[0m' # No Color

CONFIG_FILE=".kairon/config.yaml"

# read_config_base_branch prints the top-level (column 0) base_branch value from
# the kairon config, with surrounding quotes, trailing comments and whitespace
# stripped. Prints nothing if the key is absent or empty.
#
# Only simple scalar values are supported: quotes are stripped but YAML escape
# sequences are not decoded, so this can diverge from Config.BaseBranch for
# escaped values (e.g. base_branch: "a\"b"). Such values are not valid Git
# branch names anyway, so the git check-ref-format guard below rejects them and
# the script fails safe rather than branching from the wrong ref.
read_config_base_branch() {
    [ -f "$CONFIG_FILE" ] || return 0
    sed -n 's/^base_branch:[[:space:]]*//p' "$CONFIG_FILE" 2>/dev/null \
        | head -n 1 \
        | tr -d '\r' \
        | sed -e 's/^#.*$//' \
              -e 's/[[:space:]]#.*$//' \
              -e 's/[[:space:]]*$//' \
              -e 's/^"\(.*\)"$/\1/' \
              -e "s/^'\(.*\)'\$/\1/"
}

# detect_remote_default_branch prints the default branch of the origin remote,
# using the local origin/HEAD symref first and the remote itself as a fallback.
detect_remote_default_branch() {
    local ref
    ref=$(git symbolic-ref --quiet --short refs/remotes/origin/HEAD 2>/dev/null)
    if [ -n "$ref" ]; then
        echo "${ref#origin/}"
        return 0
    fi
    git ls-remote --symref origin HEAD 2>/dev/null \
        | sed -n 's|^ref:[[:space:]]*refs/heads/\([^[:space:]]*\)[[:space:]]*HEAD$|\1|p' \
        | head -n 1
}

# resolve_base_branch prints the integration branch name. First non-empty wins:
#   1. $KAIRON_BASE_BRANCH
#   2. base_branch in .kairon/config.yaml
#   3. origin's default branch (origin/HEAD)
#   4. main
resolve_base_branch() {
    local base="${KAIRON_BASE_BRANCH:-}"
    if [ -z "$base" ]; then
        base=$(read_config_base_branch)
    fi
    if [ -z "$base" ] && git remote get-url origin >/dev/null 2>&1; then
        base=$(detect_remote_default_branch)
    fi
    echo "${base:-main}"
}

if [ $# -eq 0 ]; then
    echo -e "${RED}Error: Spec name required${NC}" >&2
    echo "Usage: $0 <spec-name>" >&2
    echo "Example: $0 add-auth-flow" >&2
    exit 1
fi

strip_trailing_slashes() {
    local p="$1"
    while [ "${#p}" -gt 1 ]; do
        case "$p" in
            [A-Za-z]:/|[A-Za-z]:\\)
                break
                ;;
            */)
                p="${p%/}"
                ;;
            *)
                break
                ;;
        esac
    done
    printf '%s\n' "$p"
}

canonicalize_dir() {
    local p="$1"
    if [ -d "$p" ]; then
        local resolved
        if resolved=$(CDPATH="" cd -P -- "$p" >/dev/null 2>&1 && pwd -P && printf x); then
            resolved="${resolved%$'\n'x}"
            if command -v cygpath >/dev/null 2>&1; then
                resolved=$(cygpath -m -- "$resolved")
            else
                case "$p" in
                    [A-Za-z]:/*|[A-Za-z]:\\*)
                        case "$resolved" in
                            /[A-Za-z]|/[A-Za-z]/*)
                                local drive="${resolved:1:1}"
                                local rest="${resolved:2}"
                                drive=$(printf '%s' "$drive" | tr '[:lower:]' '[:upper:]')
                                resolved="${drive}:${rest:-/}"
                                ;;
                        esac
                        ;;
                esac
            fi
            printf '%s\n' "$resolved"
            return
        fi
    fi

    local prefix=""
    local rest="$p"
    case "$p" in
        [A-Za-z]:/*|[A-Za-z]:\\*)
            prefix="${p:0:2}"
            rest="${p:2}"
            rest="${rest//\\//}"
            ;;
        /*)
            ;;
        *)
            local cwd
            cwd=$(pwd -P)
            rest="${cwd}/${p}"
            ;;
    esac

    local -a parts=() out=()
    local scan="$rest"
    local part
    while :; do
        case "$scan" in
            */*)
                part="${scan%%/*}"
                scan="${scan#*/}"
                parts+=("$part")
                ;;
            *)
                parts+=("$scan")
                break
                ;;
        esac
    done

    for part in "${parts[@]}"; do
        case "$part" in
            ""|".")
                ;;
            "..")
                if [ "${#out[@]}" -gt 0 ]; then
                    unset 'out[${#out[@]}-1]'
                fi
                ;;
            *)
                out+=("$part")
                ;;
        esac
    done

    local joined=""
    for part in "${out[@]}"; do
        joined="${joined}/${part}"
    done
    if [ -n "$prefix" ]; then
        printf '%s\n' "${prefix}${joined:-/}"
    else
        printf '%s\n' "${joined:-/}"
    fi
}

worktree_exists_exact() {
    local expected="$1"
    local entry=""
    local list_file=""
    local rc=1
    list_file=$(mktemp) || return 2
    if ! git worktree list --porcelain -z >"$list_file" 2>/dev/null; then
        rm -f "$list_file"
        return 2
    fi
    while IFS= read -r -d '' entry; do
        if [ "$entry" = "worktree ${expected}" ]; then
            rc=0
            break
        fi
    done <"$list_file"
    rm -f "$list_file"
    return "$rc"
}

SPEC_NAME=$1
WORKTREES_DIR=$(strip_trailing_slashes "${KAIRON_WORKTREES_DIR:-.worktrees}"; printf x)
WORKTREES_DIR="${WORKTREES_DIR%$'\n'x}"
case "$WORKTREES_DIR" in
    -*) WORKTREES_DIR="./${WORKTREES_DIR}" ;;
esac
case "$WORKTREES_DIR" in
    */) WORKTREE_PATH="${WORKTREES_DIR}${SPEC_NAME}" ;;
    *)  WORKTREE_PATH="${WORKTREES_DIR}/${SPEC_NAME}" ;;
esac
BRANCH_NAME="spec/${SPEC_NAME}"

CANON_RAW=$(canonicalize_dir "$WORKTREES_DIR"; printf x)
CANON_RAW="${CANON_RAW%$'\n'x}"
CANON_WORKTREES_DIR=$(strip_trailing_slashes "$CANON_RAW"; printf x)
CANON_WORKTREES_DIR="${CANON_WORKTREES_DIR%$'\n'x}"
case "$CANON_WORKTREES_DIR" in
    */) FULL_WORKTREE_PATH="${CANON_WORKTREES_DIR}${SPEC_NAME}" ;;
    *)  FULL_WORKTREE_PATH="${CANON_WORKTREES_DIR}/${SPEC_NAME}" ;;
esac

# Idempotency: if worktree already exists, either refuse (when opt-in guard
# KAIRON_REFUSE_EXISTING_BRANCH=1 is set) or print path and exit 0
if [ -d "$WORKTREE_PATH" ]; then
    WT_EXISTS_RC=0
    worktree_exists_exact "$FULL_WORKTREE_PATH" || WT_EXISTS_RC=$?
    if [ "$WT_EXISTS_RC" -eq 2 ]; then
        echo -e "${RED}Error: Failed to list registered Git worktrees; refusing to continue.${NC}" >&2
        exit 1
    fi
    if [ "$WT_EXISTS_RC" -eq 0 ]; then
        if [ "${KAIRON_REFUSE_EXISTING_BRANCH:-0}" = "1" ]; then
            echo -e "${RED}Error: Worktree ${WORKTREE_PATH} already exists; refusing to overwrite.${NC}" >&2
            exit 1
        fi
        echo -e "${YELLOW}Worktree already exists at ${WORKTREE_PATH}${NC}" >&2
        echo "$FULL_WORKTREE_PATH"
        exit 0
    fi
fi

echo -e "${BLUE}Creating worktree for spec ${SPEC_NAME}...${NC}" >&2

# If branch already exists but worktree doesn't, either refuse (when opt-in
# guard KAIRON_REFUSE_EXISTING_BRANCH=1 is set) or remove the stale branch.
if git show-ref --verify --quiet "refs/heads/${BRANCH_NAME}"; then
    if [ "${KAIRON_REFUSE_EXISTING_BRANCH:-0}" = "1" ]; then
        echo -e "${RED}Error: Branch ${BRANCH_NAME} already exists; refusing to overwrite.${NC}" >&2
        exit 1
    fi
    echo -e "${YELLOW}Removing stale branch ${BRANCH_NAME}...${NC}" >&2
    # stdout is reserved for the worktree path; git prints "Deleted branch ..." on stdout
    git branch -D "$BRANCH_NAME" >&2
fi

# Resolve and validate the integration branch
BASE_BRANCH=$(resolve_base_branch)
CHECKED_BASE=$(git check-ref-format --branch "$BASE_BRANCH" 2>/dev/null)
if [ $? -ne 0 ] || [ "$CHECKED_BASE" != "$BASE_BRANCH" ]; then
    echo -e "${RED}Error: Invalid integration branch name: '${BASE_BRANCH}'${NC}" >&2
    exit 1
fi

# Determine the start point: the freshly fetched tip of origin/<base>
if git remote get-url origin >/dev/null 2>&1; then
    echo -e "${BLUE}Fetching origin/${BASE_BRANCH}...${NC}" >&2
    # The leading '+' force-updates the tracking ref so we always branch from the
    # current remote tip, even if the integration branch was rewritten upstream.
    if ! git fetch origin "+refs/heads/${BASE_BRANCH}:refs/remotes/origin/${BASE_BRANCH}" --quiet >&2; then
        if git rev-parse --verify --quiet "refs/remotes/origin/${BASE_BRANCH}^{commit}" >/dev/null; then
            echo -e "${YELLOW}Warning: fetch failed; using last-known origin/${BASE_BRANCH}${NC}" >&2
        else
            echo -e "${RED}Error: fetch of origin/${BASE_BRANCH} failed and no cached origin/${BASE_BRANCH} exists${NC}" >&2
            exit 1
        fi
    fi
    if ! git rev-parse --verify --quiet "refs/remotes/origin/${BASE_BRANCH}^{commit}" >/dev/null; then
        echo -e "${RED}Error: origin/${BASE_BRANCH} not found${NC}" >&2
        exit 1
    fi
    START_POINT="origin/${BASE_BRANCH}"
else
    echo -e "${YELLOW}Warning: no 'origin' remote; branching from local HEAD${NC}" >&2
    START_POINT="HEAD"
fi

START_SHA=$(git rev-parse --short "${START_POINT}^{commit}" 2>/dev/null)
echo -e "${BLUE}Branching from ${START_POINT} (${START_SHA})${NC}" >&2

# Create the worktree on a new branch (--no-track: no upstream on spec branches)
mkdir -p "$WORKTREES_DIR"
OUTPUT=$(git worktree add --no-track "$WORKTREE_PATH" -b "$BRANCH_NAME" "$START_POINT" 2>&1)
EXIT_CODE=$?
echo "$OUTPUT" | grep -v "^$" >&2
if [ $EXIT_CODE -eq 0 ]; then
    CANON_RAW=$(canonicalize_dir "$WORKTREES_DIR"; printf x)
    CANON_RAW="${CANON_RAW%$'\n'x}"
    CANON_WORKTREES_DIR=$(strip_trailing_slashes "$CANON_RAW"; printf x)
    CANON_WORKTREES_DIR="${CANON_WORKTREES_DIR%$'\n'x}"
    case "$CANON_WORKTREES_DIR" in
        */) FULL_WORKTREE_PATH="${CANON_WORKTREES_DIR}${SPEC_NAME}" ;;
        *)  FULL_WORKTREE_PATH="${CANON_WORKTREES_DIR}/${SPEC_NAME}" ;;
    esac
    echo -e "${GREEN}✓ Worktree created at ${WORKTREE_PATH} on branch ${BRANCH_NAME}${NC}" >&2
    echo "$FULL_WORKTREE_PATH"
else
    echo -e "${RED}Error: Failed to create worktree for spec ${SPEC_NAME}${NC}" >&2
    exit 1
fi
