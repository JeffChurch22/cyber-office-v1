#!/bin/bash

# Colors for output
GREEN='\033[0;32m'
BLUE='\033[0;34m'
RED='\033[0;31m'
YELLOW='\033[0;33m'
NC='\033[0m' # No Color

if [ $# -eq 0 ]; then
    echo -e "${RED}Error: Spec name required${NC}" >&2
    echo "Usage: $0 <spec-name>" >&2
    echo "Example: $0 add-auth-flow" >&2
    exit 1
fi

SPEC_NAME=$1
WORKTREES_DIR="${KAIRON_WORKTREES_DIR:-.worktrees}"
WORKTREES_DIR="${WORKTREES_DIR%/}"
WORKTREE_PATH="${WORKTREES_DIR}/${SPEC_NAME}"
BRANCH_NAME="spec/${SPEC_NAME}"
MERGE_SHA="${KAIRON_MERGE_SHA:-}"

case "$WORKTREE_PATH" in
    /*|[A-Za-z]:/*|[A-Za-z]:\\*)
        FULL_WORKTREE_PATH="$WORKTREE_PATH"
        ;;
    *)
        FULL_WORKTREE_PATH="$(pwd)/${WORKTREE_PATH}"
        ;;
esac

echo -e "${BLUE}Merging worktree for spec ${SPEC_NAME}...${NC}"

if [ -n "$MERGE_SHA" ]; then
    if ! git rev-parse --verify --quiet "${MERGE_SHA}^{commit}" >/dev/null; then
        echo -e "${RED}Error: Merge commit ${MERGE_SHA} does not exist.${NC}" >&2
        exit 1
    fi
    MERGE_TARGET="$MERGE_SHA"
    MERGE_MSG="Merge ${BRANCH_NAME} (${MERGE_SHA})"
else
    # Idempotency: if worktree/branch doesn't exist, warn and exit 0
    if ! git rev-parse --verify --quiet "refs/heads/${BRANCH_NAME}^{commit}" >/dev/null; then
        echo -e "${YELLOW}Warning: Branch ${BRANCH_NAME} does not exist. Nothing to merge.${NC}"
        exit 0
    fi
    MERGE_TARGET="$BRANCH_NAME"
    MERGE_MSG="Merge ${BRANCH_NAME}"
fi

# Attempt merge
if git merge "$MERGE_TARGET" --no-ff -m "$MERGE_MSG"; then
    echo -e "${GREEN}✓ Merge successful${NC}"

    CURRENT_BRANCH_SHA=$(git rev-parse --verify --quiet "refs/heads/${BRANCH_NAME}^{commit}" 2>/dev/null || true)
    if [ -n "$MERGE_SHA" ] && [ -n "$CURRENT_BRANCH_SHA" ] && [ "$CURRENT_BRANCH_SHA" != "$MERGE_SHA" ]; then
        echo -e "${YELLOW}Warning: Branch ${BRANCH_NAME} moved to ${CURRENT_BRANCH_SHA} (merged ${MERGE_SHA}); preserving worktree and branch.${NC}"
    else
        # Remove worktree without --force so uncommitted builder files are never destroyed.
        WORKTREE_KEPT=0
        if [ -d "$WORKTREE_PATH" ] && git worktree list --porcelain | grep -qxF "worktree ${FULL_WORKTREE_PATH}"; then
            if git worktree remove "$WORKTREE_PATH" 2>/dev/null; then
                echo -e "${GREEN}✓ Worktree removed${NC}"
            else
                WORKTREE_KEPT=1
                echo -e "${YELLOW}Warning: Worktree ${WORKTREE_PATH} has uncommitted changes; preserving worktree and branch.${NC}"
            fi
        fi

        # Delete branch only when worktree cleanup succeeded (or worktree was absent).
        if [ "$WORKTREE_KEPT" -eq 0 ] && [ -n "$CURRENT_BRANCH_SHA" ]; then
            if git branch -d "$BRANCH_NAME" 2>/dev/null; then
                echo -e "${GREEN}✓ Branch ${BRANCH_NAME} deleted${NC}"
            fi
        fi
    fi

    # Prune stale worktree entries
    git worktree prune
    echo -e "${GREEN}✓ Worktree entries pruned${NC}"
else
    # Merge failed — check for conflicts
    CONFLICTING_FILES=$(git diff --name-only --diff-filter=U 2>/dev/null)

    echo -e "${RED}✗ Merge conflict detected for spec ${SPEC_NAME}${NC}" >&2
    if [ -n "$CONFLICTING_FILES" ]; then
        echo -e "${RED}Conflicting files:${NC}" >&2
        echo "$CONFLICTING_FILES" | while read -r f; do
            echo -e "${RED}  - ${f}${NC}" >&2
        done
    fi

    # Abort the merge to restore clean state
    git merge --abort
    echo -e "${YELLOW}Merge aborted. Worktree preserved at ${WORKTREE_PATH} for manual resolution.${NC}" >&2
    exit 1
fi
